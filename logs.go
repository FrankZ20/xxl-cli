package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

func (c *Client) listLogs(start, length, group, jobID, logStatus int, filterTime string) (*pageData, error) {
	form := url.Values{}
	form.Set("start", strconv.Itoa(start))
	form.Set("length", strconv.Itoa(length))
	form.Set("jobGroup", strconv.Itoa(group))
	form.Set("jobId", strconv.Itoa(jobID))
	form.Set("logStatus", strconv.Itoa(logStatus))
	if filterTime != "" {
		form.Set("filterTime", filterTime)
	}
	return c.page("/joblog/pageList", form)
}

func cmdLog(g *globals, args []string) int {
	if len(args) == 0 {
		fmt.Println("用法: xxl log list --job <id>")
		return exitUsage
	}
	sub, rest := args[0], args[1:]
	if sub != "list" {
		fmt.Fprintf(os.Stderr, "未知 log 子命令 %q（目前支持 list）\n", sub)
		return exitUsage
	}
	return logList(g, rest)
}

func logList(g *globals, args []string) int {
	fs := flag.NewFlagSet("log list", flag.ContinueOnError)
	g.bind(fs)
	jobID := fs.Int("job", 0, "任务 id")
	group := fs.Int("group", 0, "执行器 id，0 表示全部")
	status := fs.String("status", "all", "all|success|fail|running")
	since := fs.String("since", "", "时间范围：2h、24h、2026-11-20 或 \"2026-11-20 10:00:00\"")
	limit := fs.Int("limit", 20, "条数")
	verbose := fs.Bool("verbose", false, "输出完整消息")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *jobID <= 0 {
		fmt.Fprintln(os.Stderr, "必须指定 --job <任务id>")
		return exitUsage
	}
	logStatus, err := parseLogStatus(*status)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}
	filterTime, err := buildFilterTime(*since)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}
	c, err := g.client()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	p, err := c.listLogs(0, *limit, *group, *jobID, logStatus, filterTime)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	if g.jsonOut {
		printJSON(p)
		return exitOK
	}
	if len(p.Data) == 0 {
		fmt.Println("没有符合条件的执行记录")
		return exitOK
	}
	for _, l := range p.Data {
		printLogLine(l, *verbose)
	}
	fmt.Printf("共 %d 条\n", len(p.Data))
	return exitOK
}

func parseLogStatus(s string) (int, error) {
	switch strings.ToLower(s) {
	case "all", "":
		return -1, nil
	case "success", "ok":
		return 1, nil
	case "fail", "failed", "error":
		return 2, nil
	case "running", "doing":
		return 3, nil
	}
	return -1, fmt.Errorf("--status 只支持 all|success|fail|running")
}

func buildFilterTime(since string) (string, error) {
	if since == "" {
		return "", nil
	}
	now := time.Now()
	var start time.Time
	if d, err := time.ParseDuration(since); err == nil {
		if d <= 0 {
			return "", fmt.Errorf("--since 持续时间必须大于 0（如 2h、24h）")
		}
		start = now.Add(-d)
	} else if t, err := time.ParseInLocation("2006-01-02 15:04:05", since, time.Local); err == nil {
		start = t
	} else if t, err := time.ParseInLocation("2006-01-02", since, time.Local); err == nil {
		start = t
	} else {
		return "", fmt.Errorf("无法解析 --since %q，支持 2h、2026-11-20、\"2026-11-20 10:00:00\"", since)
	}
	return start.Format("2006-01-02 15:04:05") + " - " + now.Format("2006-01-02 15:04:05"), nil
}

func statusText(l map[string]any) string {
	tc := intField(l, "triggerCode")
	hc := intField(l, "handleCode")
	switch {
	case tc != 0 && tc != 200:
		return "调度失败"
	case hc == 0:
		return "运行中"
	case hc == 200:
		return "成功"
	default:
		return "失败"
	}
}

// failureReason 区分调度层和执行层，返回可直接展示的原因。
func failureReason(l map[string]any) string {
	tc := intField(l, "triggerCode")
	hc := intField(l, "handleCode")
	if tc != 0 && tc != 200 {
		msg := cleanLogMsg(valueString(l["triggerMsg"]))
		if msg == "" {
			msg = valueString(l["triggerMsg"])
		}
		return "调度失败：" + truncate(msg, 400)
	}
	if hc != 0 && hc != 200 {
		msg := cleanLogMsg(valueString(l["handleMsg"]))
		if msg == "" {
			msg = valueString(l["handleMsg"])
		}
		return "执行失败：" + truncate(msg, 600)
	}
	return ""
}

func hintFor(reason string) string {
	switch {
	case strings.Contains(reason, "执行器地址为空"), strings.Contains(reason, "no available address"):
		return "执行器未注册或已下线，检查执行器进程和注册状态"
	case strings.Contains(reason, "connect timed out"), strings.Contains(reason, "Read timed out"), strings.Contains(reason, "Connection refused"):
		return "调度中心连不到执行器，检查执行器端口和网络"
	case strings.Contains(reason, "access token"), strings.Contains(reason, "AccessToken"):
		return "调度中心与执行器 accessToken 不一致"
	}
	return ""
}

// cleanLogMsg 去掉 xxl-job 的横幅行，保留真正的异常/输出。
func cleanLogMsg(msg string) string {
	lines := strings.Split(msg, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" || strings.HasPrefix(t, "-----------") || strings.HasPrefix(t, "xxl-job job execute") {
			continue
		}
		out = append(out, t)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func printLogLine(l map[string]any, verbose bool) {
	fmt.Printf("%-8s %s  %-4s  %s\n",
		valueString(l["id"]), timeField(l, "triggerTime"), statusText(l), valueString(l["executorAddress"]))
	reason := failureReason(l)
	if reason == "" {
		if out := cleanLogMsg(valueString(l["handleMsg"])); out != "" && verbose {
			fmt.Printf("    输出: %s\n", strings.ReplaceAll(out, "\n", "\n          "))
		}
		return
	}
	if !verbose {
		reason = truncate(reason, 160)
	}
	fmt.Printf("    原因: %s\n", strings.ReplaceAll(reason, "\n", "\n          "))
	if hint := hintFor(reason); hint != "" {
		fmt.Printf("    建议: %s\n", hint)
	}
}
