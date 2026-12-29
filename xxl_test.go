package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAuthenticateDirectAndExpireAutoRenew(t *testing.T) {
	var loginCount atomic.Int32

	mux := http.NewServeMux()
	mux.HandleFunc("/xxl-job-admin/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		_ = r.ParseForm()
		user := r.FormValue("userName")
		pass := r.FormValue("password")
		remember := r.FormValue("ifRemember")
		if user != "alice" || pass != "S3cr3t!\"\\中文" || remember != "on" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":500,"msg":"账号或密码错误"}`))
			return
		}
		loginCount.Add(1)
		http.SetCookie(w, &http.Cookie{
			Name:     "XXL_JOB_LOGIN_IDENTITY",
			Value:    "fresh_token_123",
			Path:     "/xxl-job-admin",
			HttpOnly: true,
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"msg":null}`))
	})

	mux.HandleFunc("/xxl-job-admin/jobinfo/pageList", func(w http.ResponseWriter, r *http.Request) {
		ck, err := r.Cookie("XXL_JOB_LOGIN_IDENTITY")
		if err != nil || ck.Value != "fresh_token_123" {
			// 模拟网关顺带回写过期 Cookie，验证无 Jar 冲突
			http.SetCookie(w, &http.Cookie{Name: "XXL_JOB_LOGIN_IDENTITY", Value: "stale_placeholder"})
			http.Redirect(w, r, "/xxl-job-admin/toLogin", http.StatusFound)
			return
		}
		if cookies := r.Cookies(); len(cookies) != 1 {
			http.Error(w, fmt.Sprintf("unexpected duplicate cookies: %v", cookies), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"recordsTotal":1,"recordsFiltered":1,"data":[{"id":88,"jobGroup":2,"jobDesc":"demo-job","triggerStatus":1}]}`))
	})

	mux.HandleFunc("/xxl-job-admin/jobinfo/add", func(w http.ResponseWriter, r *http.Request) {
		ck, err := r.Cookie("XXL_JOB_LOGIN_IDENTITY")
		if err != nil || ck.Value != "fresh_token_123" {
			http.Redirect(w, r, "/xxl-job-admin/toLogin", http.StatusFound)
			return
		}
		_ = r.ParseForm()
		if got := r.FormValue("author"); got != "爱丽丝" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":500,"msg":"unexpected author: ` + got + `"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200,"content":"99"}`))
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	baseURL := ts.URL + "/xxl-job-admin"

	if _, err := authenticateDirect(baseURL, "alice", "wrong", 5*time.Second); err == nil {
		t.Fatalf("expected error on wrong password")
	}

	ck, err := authenticateDirect(baseURL, "alice", "S3cr3t!\"\\中文", 5*time.Second)
	if err != nil {
		t.Fatalf("authenticateDirect failed: %v", err)
	}
	if !strings.Contains(ck, "XXL_JOB_LOGIN_IDENTITY=fresh_token_123") {
		t.Fatalf("unexpected cookie: %s", ck)
	}

	tmpDir := t.TempDir()
	cfgFile := filepath.Join(tmpDir, "config.json")
	t.Setenv("XXL_TEST_RENEW_PASS", "S3cr3t!\"\\中文")

	initialCfg := &Config{
		Current: "test-env",
		Servers: map[string]*Server{
			"test-env": {
				Addr:        baseURL,
				Author:      "爱丽丝",
				Username:    "alice",
				PasswordEnv: "XXL_TEST_RENEW_PASS",
				Cookie:      "XXL_JOB_LOGIN_IDENTITY=expired_old_token",
				Mode:        "console",
			},
		},
	}
	if err := saveConfig(initialCfg, cfgFile); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}

	beforeLogins := loginCount.Load()
	g := &globals{config: cfgFile, server: "test-env", timeout: 5 * time.Second}
	client, err := g.client()
	if err != nil {
		t.Fatalf("g.client: %v", err)
	}

	page, err := client.listJobs(0, 10, 0, -1, "", "", "")
	if err != nil {
		t.Fatalf("listJobs with expired cookie should auto-renew, got err: %v", err)
	}
	if len(page.Data) != 1 || int(idField(page.Data[0])) != 88 {
		t.Fatalf("unexpected jobs data: %+v", page.Data)
	}
	if loginCount.Load() != beforeLogins+1 {
		t.Fatalf("expected exactly 1 auto-renew login, got delta=%d", loginCount.Load()-beforeLogins)
	}

	reloaded, _, err := loadConfig(cfgFile)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	srv := reloaded.Servers["test-env"]
	if srv.Cookie != "XXL_JOB_LOGIN_IDENTITY=fresh_token_123" {
		t.Fatalf("expected renewed cookie persisted to config.json, got %q", srv.Cookie)
	}
	if srv.Password != "" {
		t.Fatalf("expected plaintext password to remain empty, got %q", srv.Password)
	}

	code := jobCreate(g, []string{"--group", "2", "--desc", "测试任务", "--cron", "0 0/5 * * * ?", "--handler", "demoHandler"})
	if code != exitOK {
		t.Fatalf("jobCreate expected exit 0, got %d", code)
	}
}

func TestRenewViaLoginHTMLAndBlocksOverriddenAddr(t *testing.T) {
	var evilLoginCalled atomic.Bool

	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/login") {
			evilLoginCalled.Store(true)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><form id="loginForm"></form></html>`))
	}))
	defer evilSrv.Close()

	realSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/xxl-job-admin/login" {
			http.SetCookie(w, &http.Cookie{Name: "XXL_JOB_LOGIN_IDENTITY", Value: "html_renewed"})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":200}`))
			return
		}
		if ck, err := r.Cookie("XXL_JOB_LOGIN_IDENTITY"); err != nil || ck.Value != "html_renewed" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><form id="loginForm"></form></html>`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"recordsTotal":0,"data":[]}`))
	}))
	defer realSrv.Close()

	cfgFile := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("XXL_TEST_HTML_PW", "pw1234")
	if err := saveConfig(&Config{
		Current: "prod",
		Servers: map[string]*Server{
			"prod": {
				Addr:        realSrv.URL + "/xxl-job-admin",
				Username:    "alice",
				PasswordEnv: "XXL_TEST_HTML_PW",
				Cookie:      "XXL_JOB_LOGIN_IDENTITY=old",
				Mode:        "console",
			},
		},
	}, cfgFile); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}

	// 1. 覆盖 --addr 时绝不能将原 profile 凭据发给第三方地址，也不得污染原配置 Cookie
	gOverride := &globals{config: cfgFile, server: "prod", addr: evilSrv.URL + "/xxl-job-admin", timeout: 5 * time.Second}
	cOverride, err := gOverride.client()
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	if _, err := cOverride.listJobs(0, 10, 0, -1, "", "", ""); err == nil {
		t.Fatalf("expected error when overridden addr triggers renew")
	}
	if evilLoginCalled.Load() {
		t.Fatalf("SECURITY VIOLATION: credentials were sent to overridden --addr!")
	}

	// 2. 地址一致且返回登录页 HTML 时应自动续期成功
	gReal := &globals{config: cfgFile, server: "prod", timeout: 5 * time.Second}
	cReal, err := gReal.client()
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	if _, err := cReal.listJobs(0, 10, 0, -1, "", "", ""); err != nil {
		t.Fatalf("expected HTML login page to trigger auto-renew, got: %v", err)
	}
}

func TestExtractLoginCookies(t *testing.T) {
	// 仅有无关 Cookie，不含 XXL_JOB_LOGIN_IDENTITY，必须返回空
	if got := extractLoginCookies([]*http.Cookie{{Name: "JSESSIONID", Value: "abc"}}); got != "" {
		t.Fatalf("expected empty when identity cookie missing, got %q", got)
	}
	// 过滤 MaxAge < 0 并按名去重保留最新值
	got := extractLoginCookies([]*http.Cookie{
		{Name: "XXL_JOB_LOGIN_IDENTITY", Value: "deleted", MaxAge: -1},
		{Name: "JSESSIONID", Value: "s1"},
		{Name: "XXL_JOB_LOGIN_IDENTITY", Value: "v1"},
		{Name: "XXL_JOB_LOGIN_IDENTITY", Value: "v2"},
	})
	if got != "JSESSIONID=s1; XXL_JOB_LOGIN_IDENTITY=v2" {
		t.Fatalf("unexpected extracted cookies: %q", got)
	}
}

func TestConfigLoginModeSwitchClearsStaleFields(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "XXL_JOB_LOGIN_IDENTITY", Value: "tok1"})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":200}`))
	}))
	defer ts.Close()

	cfgFile := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("XXL_OLD_ENV", "secret1")
	g := &globals{config: cfgFile, timeout: 5 * time.Second}

	// 先用 --password-env 登录
	code := cmdConfigLogin(g, []string{"--name", "dev", "--addr", ts.URL, "--username", "u1", "--password-env", "XXL_OLD_ENV", "--author", "A"})
	if code != exitOK {
		t.Fatalf("login with password-env failed: %d", code)
	}
	// 切换为 --no-keyring 后必须清空旧 PasswordEnv 并记录 NoKeyring=true
	code = cmdConfigLogin(g, []string{"--name", "dev", "--addr", ts.URL, "--username", "u1", "--password", "secret2", "--no-keyring", "--author", "A"})
	if code != exitOK {
		t.Fatalf("login with --no-keyring failed: %d", code)
	}
	cfg, _, err := loadConfig(cfgFile)
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	srv := cfg.Servers["dev"]
	if srv.PasswordEnv != "" || srv.Password != "" || srv.Keyring || !srv.NoKeyring {
		t.Fatalf("stale credential fields not cleared properly: %+v", srv)
	}
}

func TestConcurrentSaveConfig(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			cfg := &Config{
				Current: "dev",
				Servers: map[string]*Server{
					"dev": {Addr: "http://127.0.0.1:8080", Cookie: "XXL_JOB_LOGIN_IDENTITY=tok" + strconv.Itoa(id)},
				},
			}
			if err := saveConfig(cfg, p); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent saveConfig failed: %v", err)
	}
	if _, _, err := loadConfig(p); err != nil {
		t.Fatalf("config corrupted after concurrent writes: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("unexpected leftover temp file: %s", e.Name())
		}
	}
}

func TestJobByIDPagination(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		start, _ := strconv.Atoi(r.FormValue("start"))
		length, _ := strconv.Atoi(r.FormValue("length"))
		total := 250
		var items []string
		for i := start; i < start+length && i < total; i++ {
			items = append(items, fmt.Sprintf(`{"id":%d,"jobDesc":"job-%d"}`, i+1, i+1))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"recordsTotal":%d,"data":[%s]}`, total, strings.Join(items, ","))
	}))
	defer ts.Close()

	c := &Client{
		baseURL: ts.URL,
		http:    &http.Client{Timeout: 5 * time.Second},
		profile: &Server{Addr: ts.URL, Mode: "console"},
	}
	j, err := c.jobByID(245)
	if err != nil {
		t.Fatalf("jobByID(245) across pages failed: %v", err)
	}
	if idField(j) != 245 {
		t.Fatalf("expected id 245, got %d", idField(j))
	}
}

func TestTriggerWatchBaselineFailureDoesNotTrigger(t *testing.T) {
	var triggered atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/jobinfo/trigger") {
			triggered.Store(true)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Error(w, "log db down", http.StatusBadGateway)
	}))
	defer ts.Close()

	cfgFile := filepath.Join(t.TempDir(), "config.json")
	_ = saveConfig(&Config{Current: "dev", Servers: map[string]*Server{"dev": {Addr: ts.URL, Mode: "console"}}}, cfgFile)
	g := &globals{config: cfgFile, server: "dev", timeout: 5 * time.Second}

	code := jobTrigger(g, []string{"--id", "7", "--watch"})
	if code == exitOK {
		t.Fatalf("expected failure when baseline log query fails")
	}
	if triggered.Load() {
		t.Fatalf("task must not be triggered when --watch baseline log lookup fails")
	}
}

func TestSuggestedAuthorPriority(t *testing.T) {
	cfg := &Config{
		Current: "beta",
		Servers: map[string]*Server{
			"beta": {Addr: "http://example.com", Author: "张三"},
			"prod": {Addr: "http://example.org"},
		},
	}
	if got := cfg.suggestedAuthor(cfg.Servers["prod"], "zhangsan"); got != "张三" {
		t.Fatalf("expected suggested author 张三, got %q", got)
	}
	cfg.Servers["prod"].Author = "李四"
	if got := cfg.suggestedAuthor(cfg.Servers["prod"], "zhangsan"); got != "李四" {
		t.Fatalf("expected suggested author 李四, got %q", got)
	}
	emptyCfg := &Config{Servers: map[string]*Server{}}
	if got := emptyCfg.suggestedAuthor(&Server{}, "bob"); got != "bob" {
		t.Fatalf("expected fallback bob, got %q", got)
	}
}

func TestKeyringKeyValidation(t *testing.T) {
	if err := validateKeyringKey("xxl-cli", "profile:dev\nfind-generic-password"); err == nil {
		t.Fatalf("expected newline injection in account to be rejected")
	}
	if err := validateKeyringKey("xxl-cli", "profile:dev\r"); err == nil {
		t.Fatalf("expected CR in account to be rejected")
	}
	if err := validateKeyringKey("xxl-cli", "profile:方果&蓝马-beta"); err != nil {
		t.Fatalf("valid UTF-8 profile name should be allowed, got: %v", err)
	}
}

func TestMacKeyringRoundTrip(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Keychain test only")
	}
	testService := "xxl-cli-unit-test-tmp"
	testAccount := "profile:unit-test"
	t.Cleanup(func() {
		_ = keyringDeleteWithService(testService, testAccount)
	})

	complexPw := `P@ssw0rd! "quote" 'single' \slash $var 中文`
	if err := keyringSetWithService(testService, testAccount, "alice", complexPw); err != nil {
		t.Fatalf("keyringSetWithService failed: %v", err)
	}

	got, err := keyringGetWithService(testService, testAccount)
	if err != nil {
		t.Fatalf("keyringGetWithService failed: %v", err)
	}
	if got != complexPw {
		t.Fatalf("keyring roundtrip mismatch:\nwant: %q\ngot:  %q", complexPw, got)
	}

	updatedPw := "Updated#2026"
	if err := keyringSetWithService(testService, testAccount, "alice", updatedPw); err != nil {
		t.Fatalf("keyring update failed: %v", err)
	}
	got2, err := keyringGetWithService(testService, testAccount)
	if err != nil || got2 != updatedPw {
		t.Fatalf("keyring after update got=%q err=%v", got2, err)
	}

	if err := keyringDeleteWithService(testService, testAccount); err != nil {
		t.Fatalf("keyringDeleteWithService failed: %v", err)
	}
	if _, err := keyringGetWithService(testService, testAccount); !errors.Is(err, errKeyringNotFound) {
		t.Fatalf("expected errKeyringNotFound after delete, got: %v", err)
	}
}

func TestResolveGitHubAssetAndMirrorFallback(t *testing.T) {
	payload := []byte("dummy-archive-bytes-for-sha256-check")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	originSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream timeout", http.StatusBadGateway)
	}))
	defer originSrv.Close()

	mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer mirrorSrv.Close()

	origMirrors := defaultGitHubMirrors
	defaultGitHubMirrors = []string{mirrorSrv.URL}
	t.Cleanup(func() { defaultGitHubMirrors = origMirrors })

	wantFile := archiveName()
	rel := &ghRelease{
		TagName: "v0.2.0",
		Assets: []ghAsset{
			{
				Name:               wantFile,
				BrowserDownloadURL: originSrv.URL + "/" + wantFile,
				Digest:             "sha256:" + strings.ToUpper(hexSum),
			},
		},
	}

	dlURL, expectedHash, err := resolveGitHubAssetAndHash(rel, wantFile)
	if err != nil {
		t.Fatalf("resolveGitHubAssetAndHash: %v", err)
	}
	if expectedHash != hexSum {
		t.Fatalf("expected hash %s, got %s", hexSum, expectedHash)
	}

	data, err := downloadWithMirrorFallback(dlURL, "", true, 10<<20, 5*time.Second)
	if err != nil {
		t.Fatalf("downloadWithMirrorFallback failed: %v", err)
	}
	gotSum := sha256.Sum256(data)
	if hex.EncodeToString(gotSum[:]) != expectedHash {
		t.Fatalf("downloaded payload sha256 mismatch")
	}

	// 验证 checksums.txt 回退绝不走第三方镜像（origin 502 时应直接失败，不向 mirror 拉取 checksums.txt）
	relNoDigest := &ghRelease{
		TagName: "v0.2.0",
		Assets: []ghAsset{
			{Name: wantFile, BrowserDownloadURL: originSrv.URL + "/" + wantFile},
			{Name: "checksums.txt", BrowserDownloadURL: originSrv.URL + "/checksums.txt"},
		},
	}
	if _, _, err := resolveGitHubAssetAndHash(relNoDigest, wantFile); err == nil {
		t.Fatalf("expected checksums.txt direct fetch failure without falling back to untrusted mirror")
	}
}

func TestTruncateUTF8AndNegativeSince(t *testing.T) {
	out := truncate("你好世界测试文本", 4)
	if !utf8.ValidString(out) || out != "你好世界..." {
		t.Fatalf("unexpected UTF-8 truncate output: %q", out)
	}
	if _, err := buildFilterTime("-2h"); err == nil {
		t.Fatalf("expected negative duration in --since to be rejected")
	}
	if _, err := buildFilterTime("2h"); err != nil {
		t.Fatalf("expected positive duration 2h to succeed, got: %v", err)
	}
}

func TestInstallScriptAwkParserOnPrettyAndMinifiedJSON(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh/awk test only")
	}
	prettyJSON := `{
  "tag_name": "v0.1.1",
  "body": "fake \"tag_name\": \"v9.9.9\" inside body",
  "assets": [
    {
      "name": "xxl_darwin_arm64XtarZgz",
      "uploader": { "login": "bot", "name": "ignored" },
      "digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000"
    },
    {
      "name": "xxl_darwin_arm64.tar.gz",
      "uploader": { "login": "bot", "nested": { "a": 1 } },
      "digest": "sha256:aa25cf477438a65335924f74f99e43e0102325ede9a1b3900a02bebab41b62e1"
    },
    {
      "name": "xxl_windows_arm64.zip",
      "digest": "sha256:0f666e75f1a99fc2d01243dd15ab7b858fc56d8ef7765932ea35bd0b9842e4e2"
    }
  ]
}`
	minifiedJSON := strings.ReplaceAll(strings.ReplaceAll(prettyJSON, "\n", ""), "  ", "")

	// 提取 install.sh 中的纯 awk 函数并在两种 JSON 格式下实测
	scriptBytes, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	src := string(scriptBytes)
	start := strings.Index(src, "extract_tag_from_json_awk()")
	end := strings.Index(src, "extract_tag_from_json()")
	if start < 0 || end <= start {
		t.Fatalf("could not locate awk parser functions in install.sh")
	}
	funcs := src[start:end]

	for label, content := range map[string]string{"pretty": prettyJSON, "minified": minifiedJSON} {
		jf := filepath.Join(t.TempDir(), label+".json")
		if err := os.WriteFile(jf, []byte(content), 0o600); err != nil {
			t.Fatalf("write json: %v", err)
		}
		cmd := exec.Command("sh", "-eu", "-c", funcs+"\necho \"$(extract_tag_from_json_awk \"$1\")|$(extract_digest_from_json_awk \"xxl_darwin_arm64.tar.gz\" \"$1\")\"", "_", jf)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("awk parser (%s) failed: %v\n%s", label, err, string(out))
		}
		want := "v0.1.1|aa25cf477438a65335924f74f99e43e0102325ede9a1b3900a02bebab41b62e1"
		if strings.TrimSpace(string(out)) != want {
			t.Fatalf("awk parser (%s) mismatch:\nwant: %s\ngot:  %s", label, want, strings.TrimSpace(string(out)))
		}
	}
}

func TestConfigFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file mode check only")
	}
	p := filepath.Join(t.TempDir(), "config.json")
	if err := saveConfig(&Config{Current: "dev", Servers: map[string]*Server{"dev": {Addr: "http://127.0.0.1:8080"}}}, p); err != nil {
		t.Fatalf("saveConfig: %v", err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600, got %o", perm)
	}
}
