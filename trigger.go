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

func (c *Client) latestLogID(jobID int) (int64, error) {
	p, err := c.listLogs(0, 1, 0, jobID, -1, "")
	if err != nil {
		return 0, err
	}
	if len(p.Data) == 0 {
		return 0, nil
	}
	return idField(p.Data[0]), nil
}

func jobTrigger(g *globals, args []string) int {
	fs := flag.NewFlagSet("job trigger", flag.ContinueOnError)
	g.bind(fs)
	id := fs.Int("id", 0, "任务 id")
	param := fs.String("param", "", "执行参数 executorParam")
	address := fs.String("address", "", "指定执行器地址，默认自动路由")
	watch := fs.Bool("watch", false, "等待执行结束并输出结果")
	interval := fs.Duration("interval", 2*time.Second, "轮询间隔")
	watchTimeout := fs.Duration("watch-timeout", 10*time.Minute, "等待超时")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *id <= 0 {
		fmt.Fprintln(os.Stderr, "必须指定 --id")
		return exitUsage
	}
	if *interval <= 0 {
		fmt.Fprintln(os.Stderr, "--interval 必须大于 0")
		return exitUsage
	}
	c, err := g.client()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}

	var baseline int64
	if *watch {
		baseline, err = c.latestLogID(*id)
		if err != nil {
			fmt.Fprintf(os.Stderr, "获取触发前日志基线失败（为避免误匹配历史日志，未触发任务）: %v\n", err)
			return exitErr
		}
	}

	form := url.Values{}
	form.Set("id", strconv.Itoa(*id))
	form.Set("executorParam", *param)
	form.Set("addressList", *address)
	if _, err := c.call("/jobinfo/trigger", form); err != nil {
		fmt.Fprintf(os.Stderr, "触发失败: %v\n", err)
		return exitTriggerF
	}
	if !*watch {
		fmt.Println("已触发（异步执行，用 xxl log list --job <id> 查看结果）")
		return exitOK
	}
	return watchResult(c, *id, baseline, *interval, *watchTimeout, g.jsonOut)
}

func watchResult(c *Client, jobID int, baseline int64, interval, timeout time.Duration, jsonOut bool) int {
	deadline := time.Now().Add(timeout)
	for {
		p, err := c.listLogs(0, 20, 0, jobID, -1, "")
		if err != nil {
			fmt.Fprintf(os.Stderr, "查询执行日志失败: %v\n", err)
			return exitErr
		}
		var target map[string]any
		for _, l := range p.Data {
			if idField(l) > baseline && (target == nil || idField(l) > idField(target)) {
				target = l
			}
		}
		if target != nil {
			tc := intField(target, "triggerCode")
			hc := intField(target, "handleCode")
			if tc != 0 && tc != 200 {
				return reportResult(target, "调度失败", jsonOut)
			}
			if hc != 0 {
				status := "成功"
				if hc != 200 {
					status = "执行失败"
				}
				return reportResult(target, status, jsonOut)
			}
		}
		if time.Now().After(deadline) {
			if jsonOut {
				printJSON(map[string]any{"jobId": jobID, "status": "timeout"})
			}
			fmt.Fprintf(os.Stderr, "等待超时（%s），任务可能仍在运行：xxl log list --job %d\n", timeout, jobID)
			return exitErr
		}
		time.Sleep(interval)
	}
}

func reportResult(l map[string]any, status string, jsonOut bool) int {
	if jsonOut {
		printJSON(l)
	} else {
		fmt.Printf("结果: %s\n", status)
		fmt.Printf("日志ID: %s  触发时间: %s  执行器: %s\n",
			valueString(l["id"]), timeField(l, "triggerTime"), valueString(l["executorAddress"]))
		if reason := failureReason(l); reason != "" {
			fmt.Printf("原因: %s\n", strings.ReplaceAll(reason, "\n", "\n      "))
			if hint := hintFor(reason); hint != "" {
				fmt.Printf("建议: %s\n", hint)
			}
		} else if out := cleanLogMsg(valueString(l["handleMsg"])); out != "" {
			fmt.Printf("输出: %s\n", truncate(out, 500))
		}
	}
	switch status {
	case "成功":
		return exitOK
	case "调度失败":
		return exitTriggerF
	default:
		return exitHandleF
	}
}
