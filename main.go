package main

import (
	"flag"
	"fmt"
	"os"
	"time"
)

var (
	version   = "dev"
	commit    = "none"
	buildDate = "unknown"
)

const (
	exitOK       = 0
	exitErr      = 1
	exitUsage    = 2
	exitTriggerF = 10
	exitHandleF  = 11
)

const defaultGitHubRepo = "FrankZ20/xxl-cli"

type globals struct {
	server  string
	addr    string
	token   string
	config  string
	jsonOut bool
	timeout time.Duration
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return exitUsage
	}
	if args[0] == "version" || args[0] == "--version" {
		fmt.Printf("xxl %s (commit %s, built %s)\n", version, commit, buildDate)
		return exitOK
	}
	if args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		usage()
		return exitOK
	}

	g := &globals{timeout: 15 * time.Second}
	fs := flag.NewFlagSet("xxl", flag.ContinueOnError)
	g.bind(fs)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	rest := fs.Args()
	if len(rest) == 0 {
		usage()
		return exitUsage
	}
	cmd, sub := rest[0], rest[1:]
	switch cmd {
	case "config":
		return cmdConfig(g, sub)
	case "job":
		return cmdJob(g, sub)
	case "log":
		return cmdLog(g, sub)
	case "group":
		return cmdGroup(g, sub)
	case "self-update":
		return cmdSelfUpdate(g, sub)
	default:
		fmt.Fprintf(os.Stderr, "未知命令 %q\n\n", cmd)
		usage()
		return exitUsage
	}
}

// bind 注册所有子命令共用的全局参数。
func (g *globals) bind(fs *flag.FlagSet) {
	fs.StringVar(&g.server, "server", g.server, "服务器 profile 名称")
	fs.StringVar(&g.addr, "addr", g.addr, "调度中心地址（覆盖配置）")
	fs.StringVar(&g.token, "token", g.token, "accessToken（覆盖配置）")
	fs.StringVar(&g.config, "config", g.config, "配置文件路径")
	fs.BoolVar(&g.jsonOut, "json", g.jsonOut, "以 JSON 输出")
	fs.DurationVar(&g.timeout, "timeout", g.timeout, "单次请求超时")
}

func usage() {
	fmt.Print(`xxl - XXL-Job 命令行工具

用法:
  xxl [全局参数] <命令> [参数]

命令:
  config login|init|show|use|path 配置管理与账号登录（过期自动续期）
  job list|get|create|update|start|stop|rm|trigger
  group list                      查看执行器分组（id、appname、标题）
  log list                        查看执行记录和失败原因
  self-update [--check] [--version vX.Y.Z] [--mirror URL] [--yes]
                                  从 GitHub Releases 升级自身
  version                         显示版本

示例:
  xxl config login --name dev --addr https://xxl.example.com/xxl-job-admin
  xxl group list
  xxl job list --group 2
  xxl job trigger --id 7 --param '{"date":"2026-01-01"}' --watch
  xxl log list --job 7 --status fail --since 24h
  xxl self-update

退出码:
  0 成功  1 调用失败  2 参数错误  10 调度失败  11 执行失败
`)
}
