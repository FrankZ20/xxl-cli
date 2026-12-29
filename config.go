package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Config struct {
	Current    string             `json:"current"`
	Servers    map[string]*Server `json:"servers"`
	UpdateBase string             `json:"update_base,omitempty"`
}

type Server struct {
	Addr        string `json:"addr"`
	Author      string `json:"author,omitempty"`
	Token       string `json:"token,omitempty"`
	TokenEnv    string `json:"token_env,omitempty"`
	Username    string `json:"username,omitempty"`
	Password    string `json:"password,omitempty"`
	PasswordEnv string `json:"password_env,omitempty"`
	Keyring     bool   `json:"keyring,omitempty"`
	NoKeyring   bool   `json:"no_keyring,omitempty"`
	Cookie      string `json:"cookie,omitempty"`
	Mode        string `json:"mode,omitempty"`
	APIVersion  string `json:"api_version,omitempty"`
	JobGroup    int    `json:"job_group,omitempty"`
}

func expandHome(p string) string {
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func configPath(flagPath string) string {
	if flagPath != "" {
		return expandHome(flagPath)
	}
	if p := os.Getenv("XXL_CONFIG"); p != "" {
		return expandHome(p)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, "xxl", "config.json")
}

func loadConfig(flagPath string) (*Config, string, error) {
	p := configPath(flagPath)
	cfg := &Config{Servers: map[string]*Server{}}
	b, err := os.ReadFile(p)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, cfg); err != nil {
			return nil, p, fmt.Errorf("解析配置 %s 失败: %w", p, err)
		}
	case os.IsNotExist(err):
	default:
		return nil, p, err
	}
	if cfg.Servers == nil {
		cfg.Servers = map[string]*Server{}
	}
	return cfg, p, nil
}

// saveConfig 使用唯一随机临时文件（0600）+ Sync + Rename 原子落盘，避免多进程并发竞争或残留敏感文件。
func saveConfig(cfg *Config, p string) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmpName)
		}
	}()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, p); err != nil {
		return err
	}
	success = true
	return nil
}

func (c *Config) server(name string) (*Server, string, error) {
	name = firstNonEmpty(name, c.Current)
	if name == "" {
		if len(c.Servers) == 1 {
			for n := range c.Servers {
				name = n
			}
		} else if len(c.Servers) == 0 {
			return nil, "", fmt.Errorf("还没有配置服务器，先执行 xxl config login 或 xxl config init --addr <地址>")
		} else {
			return nil, "", fmt.Errorf("配置里有多个服务器，用 --server 或 xxl config use <名称> 指定")
		}
	}
	s := c.Servers[name]
	if s == nil {
		return nil, name, fmt.Errorf("配置里没有服务器 %q", name)
	}
	return s, name, nil
}

// suggestedAuthor 推断环境默认负责人输入框的建议默认值：
// 优先取当前 profile 已有的 Author，其次取其他已配置环境的 Author，最后取 fallback（如登录账号）。
func (c *Config) suggestedAuthor(srv *Server, fallback string) string {
	if srv != nil && strings.TrimSpace(srv.Author) != "" {
		return strings.TrimSpace(srv.Author)
	}
	if c.Current != "" {
		if cur := c.Servers[c.Current]; cur != nil && strings.TrimSpace(cur.Author) != "" {
			return strings.TrimSpace(cur.Author)
		}
	}
	names := make([]string, 0, len(c.Servers))
	for k := range c.Servers {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if s := c.Servers[k]; s != nil && strings.TrimSpace(s.Author) != "" {
			return strings.TrimSpace(s.Author)
		}
	}
	return strings.TrimSpace(fallback)
}

// promptLine 按单字节读取一行，避免与无回显密码读取共用 stdin 时产生缓冲区预读冲突。
// 遇到 EOF（Ctrl-D）时显式返回 io.EOF，不静默接受默认值。
func promptLine(label, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(os.Stderr, "%s [%s]: ", label, def)
	} else {
		fmt.Fprintf(os.Stderr, "%s: ", label)
	}
	var buf []byte
	var b [1]byte
	for {
		n, err := os.Stdin.Read(b[:])
		if n > 0 {
			if b[0] == '\n' {
				break
			}
			if b[0] != '\r' {
				buf = append(buf, b[0])
			}
		}
		if err != nil {
			if err == io.EOF {
				if len(buf) > 0 {
					break
				}
				fmt.Fprintln(os.Stderr)
				return "", io.EOF
			}
			return "", err
		}
	}
	line := strings.TrimSpace(string(buf))
	if line == "" {
		return def, nil
	}
	return line, nil
}

func (s *Server) tokenValue() string {
	if s.TokenEnv != "" {
		if v := os.Getenv(s.TokenEnv); v != "" {
			return v
		}
	}
	return s.Token
}

func (s *Server) passwordValue() string {
	if s.PasswordEnv != "" {
		if v := os.Getenv(s.PasswordEnv); v != "" {
			return v
		}
	}
	return s.Password
}

func cmdConfig(g *globals, args []string) int {
	if len(args) == 0 {
		fmt.Println("用法: xxl config login|init|show|use|path")
		return exitUsage
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "path":
		return configPathCmd(g, rest)
	case "show":
		return configShow(g, rest)
	case "use":
		return configUse(g, rest)
	case "login":
		return cmdConfigLogin(g, rest)
	case "init":
		return configInit(g, rest)
	default:
		fmt.Fprintf(os.Stderr, "未知 config 子命令 %q\n", sub)
		return exitUsage
	}
}

func configInit(g *globals, args []string) int {
	fs := flag.NewFlagSet("config init", flag.ContinueOnError)
	cfgFlag := fs.String("config", g.config, "配置文件路径")
	name := fs.String("name", "default", "profile 名称")
	addr := fs.String("addr", "", "调度中心地址，如 https://xxl.example.com/xxl-job-admin")
	author := fs.String("author", "", "该环境的默认任务负责人（建任务未传 --author 时使用）")
	token := fs.String("token", "", "accessToken（建议改用 --token-env）")
	tokenEnv := fs.String("token-env", "", "从环境变量读取 token 的变量名")
	apiVersion := fs.String("api-version", "", "xxl-job API 版本 auto|2.2|2.3")
	username := fs.String("username", "", "调度中心登录用户名")
	password := fs.String("password", "", "调度中心登录密码（明文存本机 0600 配置文件；推荐改用 xxl config login 存系统钥匙串）")
	passwordEnv := fs.String("password-env", "", "从环境变量读取登录密码的变量名")
	passwordStdin := fs.Bool("password-stdin", false, "从标准输入读取登录密码（明文存本机 0600 配置文件）")
	mode := fs.String("mode", "", "接口模式 auto|openapi|console（2.4.x 控制台接口用 console）")
	group := fs.Int("group", 0, "默认执行器 id（查日志时用）")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	explicitFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicitFlags[f.Name] = true })

	cfg, p, err := loadConfig(*cfgFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}

	isInteractive := stdinIsTTY() && !*passwordStdin
	profileName := strings.TrimSpace(*name)
	if !explicitFlags["name"] && isInteractive {
		defName := firstNonEmpty(cfg.Current, "default")
		v, perr := promptLine("profile 名称", defName)
		if perr == io.EOF {
			fmt.Fprintln(os.Stderr, "已取消")
			return exitUsage
		}
		if perr != nil {
			fmt.Fprintln(os.Stderr, "读取 profile 名称失败:", perr)
			return exitErr
		}
		if strings.TrimSpace(v) != "" {
			profileName = strings.TrimSpace(v)
		}
	}
	if profileName == "" {
		profileName = "default"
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
	if *addr != "" {
		srv.Addr = strings.TrimRight(strings.TrimSpace(*addr), "/")
	} else if isInteractive {
		v, perr := promptLine("调度中心地址（含 /xxl-job-admin）", srv.Addr)
		if perr == io.EOF {
			fmt.Fprintln(os.Stderr, "已取消")
			return exitUsage
		}
		if perr != nil {
			fmt.Fprintln(os.Stderr, "读取调度中心地址失败:", perr)
			return exitErr
		}
		if strings.TrimSpace(v) != "" {
			srv.Addr = strings.TrimRight(strings.TrimSpace(v), "/")
		}
	}
	if *token != "" {
		srv.Token = *token
		srv.TokenEnv = ""
	}
	if *tokenEnv != "" {
		srv.TokenEnv = *tokenEnv
		srv.Token = ""
	}
	if *apiVersion != "" {
		srv.APIVersion = *apiVersion
	}
	if *username != "" {
		srv.Username = strings.TrimSpace(*username)
	}
	if *password != "" {
		srv.Password = *password
		srv.PasswordEnv = ""
		srv.Keyring = false
		srv.NoKeyring = false
	}
	if *passwordStdin {
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
		if err != nil {
			fmt.Fprintln(os.Stderr, "读取标准输入失败:", err)
			return exitErr
		}
		if pw := strings.TrimRight(string(b), "\r\n"); pw != "" {
			srv.Password = pw
			srv.PasswordEnv = ""
			srv.Keyring = false
			srv.NoKeyring = false
		}
	}
	if *passwordEnv != "" {
		srv.PasswordEnv = *passwordEnv
		srv.Password = ""
		srv.Keyring = false
		srv.NoKeyring = false
	}
	if *mode != "" {
		srv.Mode = *mode
	}
	if *group > 0 {
		srv.JobGroup = *group
	}

	if explicitFlags["author"] {
		srv.Author = strings.TrimSpace(*author)
	} else if isInteractive {
		defAuthor := cfg.suggestedAuthor(srv, srv.Username)
		v, perr := promptLine("默认任务负责人（author）", defAuthor)
		if perr == io.EOF {
			fmt.Fprintln(os.Stderr, "已取消")
			return exitUsage
		}
		if perr != nil {
			fmt.Fprintln(os.Stderr, "读取默认负责人失败:", perr)
			return exitErr
		}
		if strings.TrimSpace(v) != "" {
			srv.Author = strings.TrimSpace(v)
		}
	}

	if srv.Addr == "" {
		fmt.Fprintln(os.Stderr, "必须提供 --addr，例如 --addr https://xxl.example.com/xxl-job-admin")
		return exitUsage
	}
	if !strings.Contains(srv.Addr, "://") {
		srv.Addr = "http://" + srv.Addr
	}
	u, err := url.Parse(srv.Addr)
	if err != nil || u.Host == "" {
		fmt.Fprintf(os.Stderr, "调度中心地址不合法: %s\n", srv.Addr)
		return exitUsage
	}
	if cfg.Current == "" {
		cfg.Current = profileName
	}
	if err := saveConfig(cfg, p); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	fmt.Printf("已写入 %s（profile: %s）\n", p, profileName)
	if srv.Author != "" {
		fmt.Printf("默认负责人: %s\n", srv.Author)
	}
	if cfg.Current == profileName {
		fmt.Printf("当前服务器: %s\n", profileName)
	}
	return exitOK
}

func configPathCmd(g *globals, args []string) int {
	fs := flag.NewFlagSet("config path", flag.ContinueOnError)
	cfgFlag := fs.String("config", g.config, "配置文件路径")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	fmt.Println(configPath(*cfgFlag))
	return exitOK
}

func configShow(g *globals, args []string) int {
	fs := flag.NewFlagSet("config show", flag.ContinueOnError)
	cfgFlag := fs.String("config", g.config, "配置文件路径")
	jsonFlag := fs.Bool("json", g.jsonOut, "以纯 JSON 输出")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	cfg, p, err := loadConfig(*cfgFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	masked := &Config{Current: cfg.Current, UpdateBase: cfg.UpdateBase, Servers: map[string]*Server{}}
	for name, s := range cfg.Servers {
		c := *s
		if c.Token != "" {
			c.Token = "******"
		}
		if c.Password != "" {
			c.Password = "******"
		}
		if c.Cookie != "" {
			c.Cookie = "******"
		}
		masked.Servers[name] = &c
	}
	if !*jsonFlag {
		fmt.Printf("# %s\n", p)
	}
	b, _ := json.MarshalIndent(masked, "", "  ")
	fmt.Println(string(b))
	return exitOK
}

func configUse(g *globals, args []string) int {
	fs := flag.NewFlagSet("config use", flag.ContinueOnError)
	cfgFlag := fs.String("config", g.config, "配置文件路径")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	rest := fs.Args()
	if len(rest) < 1 {
		fmt.Fprintln(os.Stderr, "用法: xxl config use <名称>")
		return exitUsage
	}
	cfg, p, err := loadConfig(*cfgFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	if cfg.Servers[rest[0]] == nil {
		fmt.Fprintf(os.Stderr, "配置里没有服务器 %q\n", rest[0])
		return exitErr
	}
	cfg.Current = rest[0]
	if err := saveConfig(cfg, p); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	fmt.Printf("当前服务器: %s\n", rest[0])
	return exitOK
}
