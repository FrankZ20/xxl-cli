package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var defaultGitHubMirrors = []string{
	"https://ghfast.top",
	"https://gh-proxy.com",
}

type latestManifest struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
}

type ghRelease struct {
	TagName string    `json:"tag_name"`
	Body    string    `json:"body"`
	Assets  []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Digest             string `json:"digest"`
}

func newFastConnectClient(totalTimeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 12 * time.Second,
	}
	return &http.Client{
		Timeout:   totalTimeout,
		Transport: tr,
	}
}

func httpGetWithHeaders(rawURL string, headers map[string]string, limit int64, timeout time.Duration) ([]byte, int, error) {
	client := newFastConnectClient(timeout)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "xxl-cli/"+version)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("请求 %s 失败: %w", rawURL, err)
	}
	defer resp.Body.Close()
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, limit))
	if rerr != nil {
		return nil, resp.StatusCode, rerr
	}
	if resp.StatusCode != http.StatusOK {
		return body, resp.StatusCode, fmt.Errorf("请求 %s 返回 HTTP %d", rawURL, resp.StatusCode)
	}
	return body, resp.StatusCode, nil
}

func httpGet(rawURL string, limit int64, timeout time.Duration) ([]byte, error) {
	b, _, err := httpGetWithHeaders(rawURL, nil, limit, timeout)
	return b, err
}

func validateGitHubRepo(repo string) error {
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || strings.ContainsAny(repo, " \t\r\n?#") {
		return fmt.Errorf("GitHub 仓库格式不合法: %q（应为 owner/repo）", repo)
	}
	return nil
}

func fetchGitHubRelease(repo, targetVer string, timeout time.Duration) (*ghRelease, error) {
	if err := validateGitHubRepo(repo); err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", repo)
	if targetVer != "" {
		apiURL = fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/%s", repo, url.PathEscape(targetVer))
	}
	headers := map[string]string{
		"Accept": "application/vnd.github+json",
	}
	if tok := firstNonEmpty(os.Getenv("XXL_GITHUB_TOKEN"), os.Getenv("GITHUB_TOKEN"), os.Getenv("GH_TOKEN")); tok != "" {
		headers["Authorization"] = "Bearer " + tok
	}
	b, code, err := httpGetWithHeaders(apiURL, headers, 4<<20, timeout)
	if err != nil {
		if code == http.StatusNotFound {
			if targetVer == "" {
				return nil, fmt.Errorf("仓库 %s 暂无已发布的 Release 版本", repo)
			}
			return nil, fmt.Errorf("仓库 %s 未找到版本 %s", repo, targetVer)
		}
		return nil, err
	}
	var rel ghRelease
	if err := json.Unmarshal(b, &rel); err != nil {
		return nil, fmt.Errorf("解析 GitHub Release 响应失败: %w", err)
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return nil, fmt.Errorf("GitHub Release 响应缺少 tag_name")
	}
	return &rel, nil
}

func parseChecksumsText(text string) map[string]string {
	m := map[string]string{}
	for _, ln := range strings.Split(text, "\n") {
		f := strings.Fields(ln)
		if len(f) >= 2 {
			name := strings.TrimPrefix(f[1], "*")
			m[name] = strings.ToLower(f[0])
		}
	}
	return m
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func applyMirror(mirror, rawURL string) string {
	mirror = strings.TrimRight(strings.TrimSpace(mirror), "/")
	if mirror == "" {
		return rawURL
	}
	return mirror + "/" + rawURL
}

func downloadWithMirrorFallback(rawURL, explicitMirror string, allowAutoMirror bool, limit int64, timeout time.Duration) ([]byte, error) {
	var candidates []string
	var labels []string

	if strings.TrimSpace(explicitMirror) != "" {
		candidates = append(candidates, applyMirror(explicitMirror, rawURL), rawURL)
		labels = append(labels, "指定镜像", "GitHub 直连")
	} else {
		candidates = append(candidates, rawURL)
		labels = append(labels, "GitHub 直连")
		if allowAutoMirror {
			for _, m := range defaultGitHubMirrors {
				candidates = append(candidates, applyMirror(m, rawURL))
				labels = append(labels, "国内加速镜像 "+m)
			}
		}
	}

	var lastErr error
	for i, u := range candidates {
		if i > 0 {
			fmt.Fprintf(os.Stderr, "提示: %s失败，尝试通过%s下载（将强制校验官方 SHA256）...\n", labels[i-1], labels[i])
		}
		data, err := httpGet(u, limit, timeout)
		if err == nil {
			return data, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// resolveGitHubAssetAndHash 返回目标归档包下载 URL 及官方可信 SHA256。
// 安全约束：SHA256 校验值仅从官方 api.github.com digest 或直连 GitHub 官方 checksums.txt 获取，绝不走第三方镜像。
func resolveGitHubAssetAndHash(rel *ghRelease, wantName string) (downloadURL string, expectedSHA256 string, err error) {
	var targetAsset *ghAsset
	var checksumAsset *ghAsset
	for i := range rel.Assets {
		a := &rel.Assets[i]
		switch a.Name {
		case wantName:
			targetAsset = a
		case "checksums.txt":
			checksumAsset = a
		}
	}
	if targetAsset == nil || targetAsset.BrowserDownloadURL == "" {
		return "", "", fmt.Errorf("Release %s 中没有适用于当前平台的安装包 %s", rel.TagName, wantName)
	}

	// 优先使用 api.github.com 官方返回的 asset digest（不经过任何第三方下载镜像）
	if strings.HasPrefix(strings.ToLower(targetAsset.Digest), "sha256:") {
		h := strings.ToLower(strings.TrimPrefix(strings.ToLower(targetAsset.Digest), "sha256:"))
		if isValidSHA256Hex(h) {
			return targetAsset.BrowserDownloadURL, h, nil
		}
	}

	if checksumAsset == nil || checksumAsset.BrowserDownloadURL == "" {
		return "", "", fmt.Errorf("Release %s 未提供官方 SHA256 摘要或 checksums.txt", rel.TagName)
	}
	// 安全兜底：checksums.txt 仅允许直连 GitHub 官方获取，防止第三方镜像同时伪造包与校验文件
	cb, derr := httpGet(checksumAsset.BrowserDownloadURL, 1<<20, 20*time.Second)
	if derr != nil {
		return "", "", fmt.Errorf("直连 GitHub 官方获取 checksums.txt 失败（为防篡改不走第三方镜像）: %w", derr)
	}
	sums := parseChecksumsText(string(cb))
	h, ok := sums[wantName]
	if !ok || !isValidSHA256Hex(h) {
		return "", "", fmt.Errorf("checksums.txt 中未找到有效的 %s 校验值", wantName)
	}
	return targetAsset.BrowserDownloadURL, h, nil
}

func fetchLatestStatic(base string) (*latestManifest, error) {
	b, err := httpGet(base+"/latest.json", 1<<20, 20*time.Second)
	if err != nil {
		return nil, err
	}
	var m latestManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("解析 latest.json 失败: %w", err)
	}
	if strings.TrimSpace(m.Version) == "" {
		return nil, fmt.Errorf("latest.json 缺少 version 字段")
	}
	return &m, nil
}

func fetchChecksumsStatic(base, ver string) (map[string]string, error) {
	b, err := httpGet(base+"/"+url.PathEscape(ver)+"/checksums.txt", 1<<20, 20*time.Second)
	if err != nil {
		return nil, err
	}
	return parseChecksumsText(string(b)), nil
}

func semverParts(s string) ([]int, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return nil, false
	}
	parts := strings.Split(s, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

func isNewer(latest, current string) bool {
	lp, ok1 := semverParts(latest)
	if !ok1 {
		return false
	}
	cp, ok2 := semverParts(current)
	if !ok2 {
		return true
	}
	n := len(lp)
	if len(cp) > n {
		n = len(cp)
	}
	for i := 0; i < n; i++ {
		var l, c int
		if i < len(lp) {
			l = lp[i]
		}
		if i < len(cp) {
			c = cp[i]
		}
		if l > c {
			return true
		}
		if l < c {
			return false
		}
	}
	return false
}

func archiveName() string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("xxl_windows_%s.zip", runtime.GOARCH)
	}
	return fmt.Sprintf("xxl_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
}

func extractBinary(name string, data []byte) ([]byte, error) {
	const maxBinSize = 200 << 20
	if strings.HasSuffix(name, ".zip") {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range zr.File {
			if !f.FileInfo().IsDir() && filepath.Base(f.Name) == "xxl.exe" {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(io.LimitReader(rc, maxBinSize))
			}
		}
		return nil, fmt.Errorf("压缩包里没有 xxl.exe")
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == "xxl" {
			return io.ReadAll(io.LimitReader(tr, maxBinSize))
		}
	}
	return nil, fmt.Errorf("压缩包里没有 xxl")
}

// replaceExecutable 原子替换自身；Windows 上先改名再写入。
func replaceExecutable(data []byte) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, ".xxl-update-*")
	if err != nil {
		return fmt.Errorf("在 %s 创建临时文件失败（目录可能不可写）: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		old := exe + ".old"
		_ = os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			return err
		}
		if err := os.Rename(tmpName, exe); err != nil {
			_ = os.Rename(old, exe)
			return err
		}
		return nil
	}
	return os.Rename(tmpName, exe)
}

func stdinIsTTY() bool {
	st, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	if st.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	// /dev/null 也是字符设备，不能当成终端
	if nul, err := os.Stat(os.DevNull); err == nil && os.SameFile(st, nul) {
		return false
	}
	return true
}

func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || strings.HasPrefix(v, "v") {
		return v
	}
	return "v" + v
}

func cmdSelfUpdate(g *globals, args []string) int {
	fs := flag.NewFlagSet("self-update", flag.ContinueOnError)
	g.bind(fs)
	check := fs.Bool("check", false, "只检查是否有新版本")
	target := fs.String("version", "", "指定版本，可用于回退")
	base := fs.String("base-url", "", "自定义静态更新源地址（不填则默认使用 GitHub Releases）")
	repoFlag := fs.String("repo", "", "GitHub 仓库（默认 "+defaultGitHubRepo+"）")
	mirrorFlag := fs.String("mirror", "", "GitHub 下载加速镜像前缀，如 https://ghfast.top")
	noMirror := fs.Bool("no-mirror", false, "禁用 GitHub 直连超时后的国内镜像自动回退")
	yes := fs.Bool("yes", false, "不确认，直接更新")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	cfgBase := ""
	if cfg, _, err := loadConfig(g.config); err == nil {
		cfgBase = cfg.UpdateBase
	}
	staticBase := strings.TrimRight(firstNonEmpty(*base, os.Getenv("XXL_UPDATE_BASE"), cfgBase), "/")

	if staticBase != "" {
		return selfUpdateFromStatic(g, staticBase, *target, *check, *yes)
	}

	repo := firstNonEmpty(*repoFlag, os.Getenv("XXL_GITHUB_REPO"), defaultGitHubRepo)
	mirror := firstNonEmpty(*mirrorFlag, os.Getenv("XXL_GITHUB_MIRROR"))
	reqTarget := ""
	if *target != "" {
		reqTarget = normalizeVersion(*target)
	}

	rel, err := fetchGitHubRelease(repo, reqTarget, g.timeout)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	targetVer := rel.TagName
	notes := strings.TrimSpace(rel.Body)

	if *check {
		return reportUpdateCheck(g.jsonOut, targetVer, notes)
	}
	if *target == "" && !isNewer(targetVer, version) {
		fmt.Printf("已是最新版本 %s\n", version)
		return exitOK
	}
	if code, ok := confirmSelfUpdate(*yes, targetVer); !ok {
		return code
	}

	wantArchive := archiveName()
	dlURL, expectedSHA256, err := resolveGitHubAssetAndHash(rel, wantArchive)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	data, err := downloadWithMirrorFallback(dlURL, mirror, !*noMirror, 200<<20, 3*time.Minute)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	return verifyAndInstallBinary(wantArchive, data, expectedSHA256, targetVer, notes)
}

func selfUpdateFromStatic(g *globals, baseURL, target string, check, yes bool) int {
	var targetVer, notes string
	if target != "" && !check {
		targetVer = normalizeVersion(target)
	} else {
		latest, err := fetchLatestStatic(baseURL)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitErr
		}
		targetVer = latest.Version
		notes = latest.Notes
		if target != "" {
			targetVer = normalizeVersion(target)
			notes = ""
		}
		if check {
			return reportUpdateCheck(g.jsonOut, targetVer, notes)
		}
		if target == "" && !isNewer(latest.Version, version) {
			fmt.Printf("已是最新版本 %s\n", version)
			return exitOK
		}
	}
	if code, ok := confirmSelfUpdate(yes, targetVer); !ok {
		return code
	}

	wantArchive := archiveName()
	sums, err := fetchChecksumsStatic(baseURL, targetVer)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	expected, ok := sums[wantArchive]
	if !ok {
		fmt.Fprintf(os.Stderr, "checksums.txt 里没有 %s\n", wantArchive)
		return exitErr
	}
	data, err := httpGet(baseURL+"/"+url.PathEscape(targetVer)+"/"+wantArchive, 200<<20, 5*time.Minute)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	return verifyAndInstallBinary(wantArchive, data, expected, targetVer, notes)
}

func reportUpdateCheck(jsonOut bool, latestVer, notes string) int {
	if jsonOut {
		printJSON(map[string]any{
			"current": version,
			"latest":  latestVer,
			"notes":   notes,
			"newer":   isNewer(latestVer, version),
		})
		return exitOK
	}
	fmt.Printf("当前版本: %s\n最新版本: %s\n", version, latestVer)
	if notes != "" {
		fmt.Printf("更新说明: %s\n", notes)
	}
	if isNewer(latestVer, version) {
		fmt.Println("有可用更新：xxl self-update")
	} else {
		fmt.Println("已是最新")
	}
	return exitOK
}

func confirmSelfUpdate(yes bool, targetVer string) (int, bool) {
	if yes {
		return exitOK, true
	}
	if !stdinIsTTY() {
		fmt.Fprintln(os.Stderr, "非交互环境不会自动升级，确认执行请加 --yes")
		return exitUsage, false
	}
	fmt.Printf("将更新 %s → %s，继续？[y/N] ", version, targetVer)
	var ans string
	fmt.Scanln(&ans)
	ans = strings.ToLower(strings.TrimSpace(ans))
	if ans != "y" && ans != "yes" {
		fmt.Println("已取消")
		return exitOK, false
	}
	return exitOK, true
}

func verifyAndInstallBinary(archive string, data []byte, expectedSHA256, targetVer, notes string) int {
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if !strings.EqualFold(actual, expectedSHA256) {
		fmt.Fprintf(os.Stderr, "sha256 校验失败：期望 %s，实际 %s\n", expectedSHA256, actual)
		return exitErr
	}
	binData, err := extractBinary(archive, data)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	if err := replaceExecutable(binData); err != nil {
		fmt.Fprintf(os.Stderr, "替换可执行文件失败: %v\n", err)
		return exitErr
	}
	fmt.Printf("已更新到 %s\n", targetVer)
	if notes != "" {
		fmt.Printf("更新说明: %s\n", notes)
	}
	return exitOK
}
