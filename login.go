package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	loginCookieName = "XXL_JOB_LOGIN_IDENTITY"
	loginCookieKey  = loginCookieName + "="
)

// authenticateDirect 直接调用调度中心 POST /login 校验账号密码，并返回会话 Cookie。
func authenticateDirect(baseURL, username, password string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	httpClient := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	form := url.Values{}
	form.Set("userName", username)
	form.Set("password", password)
	form.Set("ifRemember", "on")

	loginEndpoint := strings.TrimRight(baseURL, "/") + "/login"
	req, err := http.NewRequest(http.MethodPost, loginEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求 %s 失败: %w", loginEndpoint, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return "", fmt.Errorf("登录接口返回重定向 %d -> %s（请检查地址是否包含 /xxl-job-admin 上下文路径）",
			resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("登录接口返回 HTTP %d: %s", resp.StatusCode, truncate(string(body), 200))
	}

	var r returnT
	if err := json.Unmarshal(body, &r); err != nil {
		if strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
			return "", fmt.Errorf("登录接口返回了 HTML 页面而非 JSON（请确认地址格式如 https://host/xxl-job-admin）")
		}
		return "", fmt.Errorf("解析登录响应失败: %s", truncate(string(body), 200))
	}
	if r.Code != 200 {
		msg := strings.TrimSpace(r.Msg)
		if msg == "" {
			msg = "账号或密码错误"
		}
		return "", fmt.Errorf("登录失败: %s（账号 %s）", msg, username)
	}

	cookieHeader := extractLoginCookies(resp.Cookies())
	if cookieHeader == "" {
		return "", fmt.Errorf("登录响应成功但未返回 %s 会话 Cookie（请检查调度中心地址或反向代理配置）", loginCookieName)
	}
	return cookieHeader, nil
}

// extractLoginCookies 提取登录响应中的有效 Cookie：过滤 MaxAge<0 删指令、按名去重保留最新值，
// 且严格要求包含 XXL_JOB_LOGIN_IDENTITY，避免把网关下发的无关 Cookie 误判为登录成功。
func extractLoginCookies(cookies []*http.Cookie) string {
	var order []string
	values := map[string]string{}
	for _, ck := range cookies {
		if ck.Name == "" || ck.Value == "" || ck.MaxAge < 0 {
			continue
		}
		if _, exists := values[ck.Name]; !exists {
			order = append(order, ck.Name)
		}
		values[ck.Name] = ck.Value
	}
	if values[loginCookieName] == "" {
		return ""
	}
	parts := make([]string, 0, len(order))
	for _, name := range order {
		parts = append(parts, name+"="+values[name])
	}
	return strings.Join(parts, "; ")
}

type cookieCapture struct {
	mu     sync.Mutex
	cookie string
	done   chan struct{}
	once   sync.Once
}

func (c *cookieCapture) set(v string) {
	if !strings.Contains(v, loginCookieKey) {
		return
	}
	c.mu.Lock()
	c.cookie = v
	c.mu.Unlock()
	c.once.Do(func() { close(c.done) })
}

func (c *cookieCapture) get() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cookie
}

// loginProxy 把浏览器请求原样转发到调度中心，并捕获登录后的 Cookie（--browser 兜底模式）。
type loginProxy struct {
	scheme string
	host   string
	cap    *cookieCapture
	client *http.Client
}

var hopHeaders = []string{
	"Connection", "Proxy-Connection", "Keep-Alive",
	"Proxy-Authenticate", "Proxy-Authorization",
	"Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

func (p *loginProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p.client == nil {
		p.client = &http.Client{
			Timeout: 60 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	if c := r.Header.Get("Cookie"); c != "" {
		p.cap.set(c)
	}

	outURL := url.URL{Scheme: p.scheme, Host: p.host, Path: r.URL.Path, RawQuery: r.URL.RawQuery}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, outURL.String(), r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	for k, vs := range r.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	for _, h := range hopHeaders {
		req.Header.Del(h)
	}
	req.Host = p.host
	req.ContentLength = r.ContentLength

	resp, err := p.client.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	for _, h := range hopHeaders {
		w.Header().Del(h)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func openBrowser(u string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	return cmd.Start()
}

func cmdConfigLogin(g *globals, args []string) int {
	fs := flag.NewFlagSet("config login", flag.ContinueOnError)
	cfgFlag := fs.String("config", g.config, "配置文件路径")
	nameFlag := fs.String("name", "", "profile 名称")
	addrFlag := fs.String("addr", "", "调度中心地址（含 /xxl-job-admin）")
	userFlag := fs.String("username", "", "登录账号")
	passFlag := fs.String("password", "", "登录密码（更推荐交互隐藏输入或 --password-stdin）")
	passStdin := fs.Bool("password-stdin", false, "从标准输入读取登录密码")
	passEnv := fs.String("password-env", "", "从指定环境变量读取登录密码（并用于过期自动续期）")
	authorFlag := fs.String("author", "", "该环境的默认任务负责人（建任务未传 --author 时使用）")
	savePass := fs.Bool("save-password", false, "将密码保存到本机 config.json（0600，适用于无系统钥匙串环境）")
	noKeyring := fs.Bool("no-keyring", false, "不将密码写入系统凭据库（仅保存本次登录 Cookie）")
	useBrowser := fs.Bool("browser", false, "使用浏览器网页登录代替终端账号密码输入")
	noBrowser := fs.Bool("no-browser", false, "浏览器模式下只打印地址，不自动打开浏览器")
	timeout := fs.Duration("timeout", 5*time.Minute, "登录超时时间（直连模式默认 15s，显式传参时生效）")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	explicitFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicitFlags[f.Name] = true })

	cfg, cfgPath, err := loadConfig(*cfgFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}

	isInteractive := stdinIsTTY() && !*passStdin

	profileName := strings.TrimSpace(*nameFlag)
	if profileName == "" {
		if !isInteractive {
			fmt.Fprintln(os.Stderr, "非交互环境请用 --name 指定 profile")
			return exitUsage
		}
		v, perr := promptLine("profile 名称", cfg.Current)
		if perr == io.EOF {
			fmt.Fprintln(os.Stderr, "已取消")
			return exitUsage
		}
		if perr != nil {
			fmt.Fprintln(os.Stderr, "读取输入失败:", perr)
			return exitErr
		}
		profileName = strings.TrimSpace(v)
	}
	if profileName == "" {
		fmt.Fprintln(os.Stderr, "profile 名称不能为空")
		return exitUsage
	}
	if err := validateKeyringKey(keyringServiceName, keyringAccountKey(profileName)); err != nil {
		fmt.Fprintln(os.Stderr, "profile 名称包含非法控制字符")
		return exitUsage
	}

	srv := cfg.Servers[profileName]
	if srv == nil {
		srv = &Server{}
		cfg.Servers[profileName] = srv
	}

	addr := strings.TrimRight(strings.TrimSpace(*addrFlag), "/")
	if addr == "" {
		if isInteractive {
			addr, err = promptLine("调度中心地址（含 /xxl-job-admin）", srv.Addr)
			if err == io.EOF {
				fmt.Fprintln(os.Stderr, "已取消")
				return exitUsage
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "读取输入失败:", err)
				return exitErr
			}
			addr = strings.TrimRight(strings.TrimSpace(addr), "/")
		} else {
			addr = srv.Addr
		}
	}
	if addr == "" {
		fmt.Fprintln(os.Stderr, "调度中心地址不能为空")
		return exitUsage
	}
	if !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" {
		fmt.Fprintf(os.Stderr, "地址不合法: %s\n", addr)
		return exitUsage
	}

	srv.Addr = addr
	if srv.Mode == "" {
		srv.Mode = "console"
	}
	if cfg.Current == "" {
		cfg.Current = profileName
	}

	if *useBrowser {
		return loginViaBrowser(cfg, cfgPath, srv, profileName, u, explicitFlags["author"], *authorFlag, isInteractive, *noBrowser, *timeout)
	}

	username := strings.TrimSpace(*userFlag)
	if username == "" {
		if isInteractive {
			username, err = promptLine("登录账号", srv.Username)
			if err == io.EOF {
				fmt.Fprintln(os.Stderr, "已取消")
				return exitUsage
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "读取账号失败:", err)
				return exitErr
			}
			username = strings.TrimSpace(username)
		} else {
			username = srv.Username
		}
	}
	if username == "" {
		fmt.Fprintln(os.Stderr, "登录账号不能为空（可用 --username 指定）")
		return exitUsage
	}

	var password string
	switch {
	case *passFlag != "":
		password = *passFlag
	case *passStdin:
		b, rerr := io.ReadAll(io.LimitReader(os.Stdin, 4096))
		if rerr != nil {
			fmt.Fprintln(os.Stderr, "读取标准输入密码失败:", rerr)
			return exitErr
		}
		password = strings.TrimRight(string(b), "\r\n")
	case *passEnv != "":
		password = os.Getenv(*passEnv)
		if password == "" {
			fmt.Fprintf(os.Stderr, "环境变量 %s 为空或未设置\n", *passEnv)
			return exitUsage
		}
	case isInteractive:
		existing := existingPasswordFor(profileName, srv)
		pwLabel := "登录密码: "
		if existing != "" {
			pwLabel = "登录密码（留空回车沿用已保存密码）: "
		}
		password, err = readPasswordPrompt(pwLabel)
		if err == io.EOF {
			fmt.Fprintln(os.Stderr, "已取消")
			return exitUsage
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "读取密码失败:", err)
			return exitErr
		}
		if password == "" && existing != "" {
			password = existing
		}
	default:
		password = existingPasswordFor(profileName, srv)
	}
	if password == "" {
		fmt.Fprintln(os.Stderr, "登录密码不能为空（非交互环境可用 --password-stdin 或 --password-env）")
		return exitUsage
	}

	reqTimeout := g.timeout
	if explicitFlags["timeout"] {
		reqTimeout = *timeout
	}
	if reqTimeout <= 0 {
		reqTimeout = 15 * time.Second
	}
	cookieHeader, err := authenticateDirect(addr, username, password, reqTimeout)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}

	// 登录验证通过后再配置该环境的默认任务负责人（author），避免密码输错多填一步
	if explicitFlags["author"] {
		srv.Author = strings.TrimSpace(*authorFlag)
	} else if isInteractive {
		defAuthor := cfg.suggestedAuthor(srv, username)
		authorVal, perr := promptLine("默认任务负责人（author）", defAuthor)
		if perr == io.EOF {
			fmt.Fprintln(os.Stderr, "已取消")
			return exitUsage
		}
		if perr != nil {
			fmt.Fprintln(os.Stderr, "读取默认负责人失败:", perr)
			return exitErr
		}
		if strings.TrimSpace(authorVal) != "" {
			srv.Author = strings.TrimSpace(authorVal)
		}
	} else if srv.Author == "" {
		srv.Author = username
	}

	srv.Username = username
	srv.Cookie = cookieHeader

	autoRenewNote := ""
	switch {
	case *passEnv != "":
		srv.PasswordEnv = *passEnv
		srv.Password = ""
		srv.Keyring = false
		srv.NoKeyring = false
		_ = keyringDelete(profileName)
		autoRenewNote = fmt.Sprintf("过期将通过环境变量 %s 自动续期", *passEnv)
	case *savePass:
		srv.Password = password
		srv.PasswordEnv = ""
		srv.Keyring = false
		srv.NoKeyring = false
		_ = keyringDelete(profileName)
		autoRenewNote = "密码已存入本机 0600 配置文件，过期自动续期"
	case *noKeyring:
		srv.Password = ""
		srv.PasswordEnv = ""
		srv.Keyring = false
		srv.NoKeyring = true
		_ = keyringDelete(profileName)
		autoRenewNote = "仅保存会话 Cookie（未启用凭据库自动续期）"
	default:
		srv.PasswordEnv = ""
		srv.Password = ""
		srv.NoKeyring = false
		if kerr := keyringSet(profileName, username, password); kerr != nil {
			srv.Keyring = false
			if errors.Is(kerr, errKeyringUnavailable) {
				fmt.Fprintln(os.Stderr, "提示: 当前系统无可用钥匙串，仅保存长期会话 Cookie（如需过期自动续期可加 --password-env 或 --save-password）")
			} else {
				fmt.Fprintf(os.Stderr, "提示: 写入系统凭据库失败（%v），仅保存会话 Cookie\n", kerr)
			}
			autoRenewNote = "仅保存会话 Cookie"
		} else {
			srv.Keyring = true
			autoRenewNote = "密码已存入系统凭据库，Cookie 过期时自动静默续期"
		}
	}

	if err := saveConfig(cfg, cfgPath); err != nil {
		fmt.Fprintln(os.Stderr, "保存配置失败:", err)
		return exitErr
	}

	fmt.Printf("登录成功并已保存（profile: %s，账号: %s", profileName, username)
	if srv.Author != "" {
		fmt.Printf("，默认负责人: %s", srv.Author)
	}
	fmt.Println("）")
	if autoRenewNote != "" {
		fmt.Println("续期策略:", autoRenewNote)
	}
	if cfg.Current != profileName {
		fmt.Printf("提示: 当前激活环境为 %q，切换可执行: xxl config use %q\n", cfg.Current, profileName)
	}
	return exitOK
}

func existingPasswordFor(profileName string, srv *Server) string {
	if srv != nil {
		if pw := srv.passwordValue(); pw != "" {
			return pw
		}
	}
	if pw, err := keyringGet(profileName); err == nil && pw != "" {
		return pw
	}
	return ""
}

func loginViaBrowser(cfg *Config, cfgPath string, srv *Server, profileName string, u *url.URL, hasExplicitAuthor bool, authorFlag string, isInteractive, noBrowser bool, timeout time.Duration) int {
	if hasExplicitAuthor {
		srv.Author = strings.TrimSpace(authorFlag)
	} else if isInteractive {
		defAuthor := cfg.suggestedAuthor(srv, srv.Username)
		authorVal, perr := promptLine("默认任务负责人（author）", defAuthor)
		if perr == io.EOF {
			fmt.Fprintln(os.Stderr, "已取消")
			return exitUsage
		}
		if perr != nil {
			fmt.Fprintln(os.Stderr, "读取默认负责人失败:", perr)
			return exitErr
		}
		if strings.TrimSpace(authorVal) != "" {
			srv.Author = strings.TrimSpace(authorVal)
		}
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "本地端口监听失败:", err)
		return exitErr
	}
	port := ln.Addr().(*net.TCPAddr).Port

	rb := make([]byte, 4)
	if _, err := rand.Read(rb); err != nil {
		fmt.Fprintln(os.Stderr, "生成随机域名失败:", err)
		return exitErr
	}
	localHost := "p" + hex.EncodeToString(rb) + ".localhost"
	loginURL := fmt.Sprintf("http://%s:%d%s/toLogin", localHost, port, strings.TrimRight(u.Path, "/"))

	cap := &cookieCapture{done: make(chan struct{})}
	proxySrv := &http.Server{Handler: &loginProxy{scheme: u.Scheme, host: u.Host, cap: cap}}
	go proxySrv.Serve(ln)
	defer proxySrv.Close()

	fmt.Printf("登录地址: %s\n", loginURL)
	if !noBrowser {
		if err := openBrowser(loginURL); err != nil {
			fmt.Fprintf(os.Stderr, "自动打开浏览器失败（%v），请手动打开上面的地址\n", err)
		}
	}
	fmt.Println("在页面里登录，成功后会自动保存会话；Ctrl-C 取消")

	select {
	case <-cap.done:
	case <-time.After(timeout):
		fmt.Fprintln(os.Stderr, "等待登录超时")
		return exitErr
	}

	srv.Cookie = cap.get()
	if err := saveConfig(cfg, cfgPath); err != nil {
		fmt.Fprintln(os.Stderr, "保存会话失败:", err)
		return exitErr
	}
	fmt.Printf("已保存登录会话（profile: %s）\n", profileName)
	time.Sleep(1500 * time.Millisecond)
	return exitOK
}
