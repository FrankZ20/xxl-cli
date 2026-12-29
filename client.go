package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type APIError struct {
	Code int
	Msg  string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("调度中心返回 %d: %s", e.Code, e.Msg)
}

type Client struct {
	baseURL         string
	token           string
	http            *http.Client
	apiVersion      string
	profile         *Server
	profileName     string
	groupTitleCache map[int]string
	cfg             *Config
	cfgPath         string
}

func (g *globals) client() (*Client, error) {
	cfg, p, err := loadConfig(g.config)
	if err != nil {
		return nil, err
	}
	srv, name, err := cfg.server(g.server)
	if err != nil {
		return nil, err
	}
	addr := firstNonEmpty(g.addr, os.Getenv("XXL_ADDR"), srv.Addr)
	if addr == "" {
		return nil, fmt.Errorf("没有配置调度中心地址，执行 xxl config login 或 xxl config init --addr <地址>")
	}
	token := firstNonEmpty(g.token, os.Getenv("XXL_TOKEN"), srv.tokenValue())
	api := srv.APIVersion
	if api == "" {
		api = "auto"
	}
	// 不使用 http.Client.Jar：Cookie 由 Client 显式通过请求头管理，避免 302 附带 Set-Cookie 与续期后的新 Cookie 冲突叠加。
	return &Client{
		baseURL: strings.TrimRight(addr, "/"),
		token:   token,
		http: &http.Client{
			Timeout: g.timeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		apiVersion:  api,
		profile:     srv,
		profileName: name,
		cfg:         cfg,
		cfgPath:     p,
	}, nil
}

type loginRequiredError struct{ loc string }

func (e *loginRequiredError) Error() string {
	return fmt.Sprintf("调度中心要求登录（%s）", e.loc)
}

func (c *Client) post(path string, form url.Values) ([]byte, error) {
	body, err := c.postOnce(path, form)
	var lr *loginRequiredError
	if errors.As(err, &lr) {
		if rerr := c.renewSession(); rerr != nil {
			return nil, rerr
		}
		return c.postOnce(path, form)
	}
	return body, err
}

// renewSession 在检测到 Cookie 失效/未登录时，自动从环境变量、系统凭据库或配置文件取出密码重新登录，
// 更新内存与 config.json 中的 Cookie，以便调用方无缝重试原命令。
func (c *Client) renewSession() error {
	nameFlag := ""
	if c.profileName != "" {
		nameFlag = fmt.Sprintf(" --name %q", c.profileName)
	}
	if c.profile == nil || strings.TrimSpace(c.profile.Username) == "" {
		return fmt.Errorf("登录会话已过期或未登录：请执行 xxl config login%s 登录", nameFlag)
	}

	// 若通过 --addr 或 XXL_ADDR 覆盖了目标地址，拒绝将原 profile 的凭据发给新地址，也禁止污染原 profile 的 Cookie。
	profileAddr := strings.TrimRight(strings.TrimSpace(c.profile.Addr), "/")
	if profileAddr != "" && strings.TrimRight(c.baseURL, "/") != profileAddr {
		return fmt.Errorf("当前目标地址 %s 与 profile %q 配置地址 %s 不一致，为防凭据泄露已跳过自动续期；请使用对应 --server 或先登录该环境",
			c.baseURL, c.profileName, profileAddr)
	}

	username := strings.TrimSpace(c.profile.Username)
	pw, prompted := c.resolveRenewPassword(username)
	if pw == "" {
		return fmt.Errorf("登录会话已过期，且未找到 %s 的保存凭据：请执行 xxl config login%s 重新登录", username, nameFlag)
	}

	// 清空已失效的旧 Cookie，避免重登与后续重试继续携带过期 Cookie
	c.profile.Cookie = ""

	timeout := 15 * time.Second
	if c.http != nil && c.http.Timeout > 0 {
		timeout = c.http.Timeout
	}
	newCookie, err := authenticateDirect(c.baseURL, username, pw, timeout)
	if err != nil {
		return fmt.Errorf("会话过期自动续期失败: %w（可执行 xxl config login%s 更新密码）", err, nameFlag)
	}

	c.profile.Cookie = newCookie
	if prompted && !c.profile.NoKeyring && c.profileName != "" && c.profile.PasswordEnv == "" && c.profile.Password == "" {
		if kerr := keyringSet(c.profileName, username, pw); kerr == nil {
			c.profile.Keyring = true
		}
	}
	if c.cfg != nil && c.cfgPath != "" {
		if serr := saveConfig(c.cfg, c.cfgPath); serr != nil {
			fmt.Fprintf(os.Stderr, "警告: 会话已续期但写回配置文件失败（%v），下次执行可能需重新登录\n", serr)
		}
	}
	return nil
}

func (c *Client) resolveRenewPassword(username string) (pw string, prompted bool) {
	if c.profile != nil {
		if v := c.profile.passwordValue(); v != "" {
			return v, false
		}
	}
	if c.profileName != "" && (c.profile == nil || !c.profile.NoKeyring) {
		if v, err := keyringGet(c.profileName); err == nil && v != "" {
			return v, false
		}
	}
	if stdinIsTTY() {
		label := fmt.Sprintf("[%s] 登录会话已过期，请输入 %s 的密码自动续期: ", firstNonEmpty(c.profileName, "default"), username)
		if v, err := readPasswordPrompt(label); err == nil && v != "" {
			return v, true
		}
	}
	return "", false
}

func (c *Client) postOnce(path string, form url.Values) ([]byte, error) {
	req, err := http.NewRequest(http.MethodPost, c.baseURL+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("XXL-JOB-ACCESS-TOKEN", c.token)
	}
	if c.profile != nil && c.profile.Cookie != "" {
		req.Header.Set("Cookie", c.profile.Cookie)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", c.baseURL+path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		loc := resp.Header.Get("Location")
		if strings.Contains(strings.ToLower(loc), "tologin") {
			return nil, &loginRequiredError{loc: loc}
		}
		return nil, fmt.Errorf("调度中心返回重定向 %d -> %s", resp.StatusCode, loc)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		lowerBody := strings.ToLower(string(body))
		if strings.Contains(lowerBody, "loginform") || strings.Contains(lowerBody, "tologin") {
			return nil, &loginRequiredError{loc: "/toLogin"}
		}
		return nil, fmt.Errorf("请求 %s 返回了网页而不是 JSON，通常是地址不对、accessToken 错误或接口不存在", path)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("请求 %s 返回 HTTP %d: %s", path, resp.StatusCode, truncate(string(body), 300))
	}
	return body, nil
}

type returnT struct {
	Code    int             `json:"code"`
	Msg     string          `json:"msg"`
	Content json.RawMessage `json:"content"`
}

func (c *Client) call(path string, form url.Values) (json.RawMessage, error) {
	body, err := c.post(c.apiPath(path), form)
	if err != nil {
		return nil, err
	}
	var r returnT
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("解析 %s 响应失败: %s", path, truncate(string(body), 300))
	}
	if r.Code != 200 {
		return nil, &APIError{Code: r.Code, Msg: r.Msg}
	}
	return r.Content, nil
}

type pageData struct {
	RecordsTotal    int              `json:"recordsTotal"`
	RecordsFiltered int              `json:"recordsFiltered"`
	Data            []map[string]any `json:"data"`
}

// isConsole 表示走 2.4.x 控制台接口（/jobinfo、/joblog），否则走 2.2/2.3 的 /api 前缀。
func (c *Client) isConsole() bool {
	return c.profile != nil && strings.EqualFold(c.profile.Mode, "console")
}

func (c *Client) apiPath(p string) string {
	if c.isConsole() {
		return p
	}
	return "/api" + p
}

func (c *Client) page(path string, form url.Values) (*pageData, error) {
	body, err := c.post(c.apiPath(path), form)
	if err != nil {
		return nil, err
	}
	// 2.3 OpenAPI 用 ReturnT 包一层，2.4 控制台接口直接返回分页 Map
	var r returnT
	if err := json.Unmarshal(body, &r); err == nil && r.Code != 0 {
		if r.Code != 200 {
			return nil, &APIError{Code: r.Code, Msg: r.Msg}
		}
		body = r.Content
	}
	var p pageData
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("解析 %s 响应失败: %s", path, truncate(string(body), 300))
	}
	return &p, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// truncate 按 Unicode rune 截断，避免截断多字节 UTF-8 中文字符产生乱码。
func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "..."
}

// valueString 兼容 JSON 数字/字符串/布尔，统一转成字符串。
func valueString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1e15 {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	default:
		return fmt.Sprint(x)
	}
}

func intField(m map[string]any, key string) int {
	v, ok := m[key]
	if !ok {
		return 0
	}
	switch x := v.(type) {
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	}
	return 0
}

func idField(m map[string]any) int64 {
	switch x := m["id"].(type) {
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

// timeField 兼容 epoch 毫秒和已格式化的字符串两种返回形式。
func timeField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case float64:
		if x == 0 {
			return ""
		}
		return time.UnixMilli(int64(x)).Format("2006-01-02 15:04:05")
	case string:
		return x
	case json.Number:
		n, _ := x.Int64()
		if n == 0 {
			return ""
		}
		return time.UnixMilli(n).Format("2006-01-02 15:04:05")
	}
	return ""
}

func printJSON(v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	fmt.Println(string(b))
}
