package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

func (c *Client) listJobs(start, length, group, triggerStatus int, desc, handler, author string) (*pageData, error) {
	form := url.Values{}
	form.Set("start", strconv.Itoa(start))
	form.Set("length", strconv.Itoa(length))
	form.Set("jobGroup", strconv.Itoa(group))
	form.Set("triggerStatus", strconv.Itoa(triggerStatus))
	form.Set("jobDesc", desc)
	form.Set("executorHandler", handler)
	form.Set("author", author)
	return c.page("/jobinfo/pageList", form)
}

func (c *Client) jobByID(id int) (map[string]any, error) {
	const pageSize = 200
	for start := 0; ; {
		p, err := c.listJobs(start, pageSize, 0, -1, "", "", "")
		if err != nil {
			return nil, err
		}
		for _, j := range p.Data {
			if int(idField(j)) == id {
				return j, nil
			}
		}
		if len(p.Data) == 0 {
			break
		}
		start += len(p.Data)
		if p.RecordsTotal > 0 && start >= p.RecordsTotal {
			break
		}
		if len(p.Data) < pageSize {
			break
		}
	}
	return nil, fmt.Errorf("没有找到 id=%d 的任务", id)
}

// detectAPIVersion 优先用显式配置，其次按任务字段探测 2.2 / 2.3。
func (c *Client) detectAPIVersion(job map[string]any) string {
	if c.apiVersion == "2.2" || c.apiVersion == "2.3" {
		return c.apiVersion
	}
	if job != nil {
		if _, ok := job["scheduleType"]; ok {
			return "2.3"
		}
		if _, ok := job["jobCron"]; ok {
			return "2.2"
		}
	}
	if p, err := c.listJobs(0, 1, 0, -1, "", "", ""); err == nil && len(p.Data) > 0 {
		if _, ok := p.Data[0]["scheduleType"]; ok {
			return "2.3"
		}
		if _, ok := p.Data[0]["jobCron"]; ok {
			return "2.2"
		}
	}
	return "2.3"
}

func cronOf(j map[string]any) string {
	if v := valueString(j["scheduleConf"]); v != "" {
		return v
	}
	return valueString(j["jobCron"])
}

func cmdJob(g *globals, args []string) int {
	if len(args) == 0 {
		fmt.Println("用法: xxl job list|get|create|update|start|stop|rm|trigger")
		return exitUsage
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		return jobList(g, rest)
	case "get":
		return jobGet(g, rest)
	case "create":
		return jobCreate(g, rest)
	case "update":
		return jobUpdate(g, rest)
	case "start", "stop":
		return jobStartStop(g, sub, rest)
	case "rm":
		return jobRemove(g, rest)
	case "trigger":
		return jobTrigger(g, rest)
	default:
		fmt.Fprintf(os.Stderr, "未知 job 子命令 %q\n", sub)
		return exitUsage
	}
}

func jobList(g *globals, args []string) int {
	fs := flag.NewFlagSet("job list", flag.ContinueOnError)
	g.bind(fs)
	group := fs.Int("group", 0, "执行器 id，0 表示全部")
	status := fs.String("status", "all", "all|running|stopped")
	keyword := fs.String("keyword", "", "按任务描述过滤")
	handler := fs.String("handler", "", "按 executorHandler 过滤")
	author := fs.String("author", "", "按负责人过滤")
	limit := fs.Int("limit", 100, "返回条数")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	ts, err := parseJobStatus(*status)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}
	c, err := g.client()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	p, err := c.listJobs(0, *limit, *group, ts, *keyword, *handler, *author)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	if g.jsonOut {
		printJSON(p)
		return exitOK
	}
	if len(p.Data) == 0 {
		fmt.Println("没有符合条件的任务")
		return exitOK
	}
	titles := c.groupTitles()
	for _, j := range p.Data {
		state := "停止"
		if intField(j, "triggerStatus") == 1 {
			state = "运行中"
		}
		groupLabel := valueString(j["jobGroup"])
		if t := titles[intField(j, "jobGroup")]; t != "" {
			groupLabel = groupLabel + "(" + t + ")"
		}
		fmt.Printf("%-5s [%s] group=%s  handler=%s  cron=%q  %s\n",
			valueString(j["id"]), state, groupLabel,
			valueString(j["executorHandler"]), cronOf(j), valueString(j["jobDesc"]))
	}
	fmt.Printf("共 %d 条（recordsTotal=%d）\n", len(p.Data), p.RecordsTotal)
	return exitOK
}

func parseJobStatus(s string) (int, error) {
	switch strings.ToLower(s) {
	case "all", "":
		return -1, nil
	case "running", "start":
		return 1, nil
	case "stopped", "stop":
		return 0, nil
	}
	return -1, fmt.Errorf("--status 只支持 all|running|stopped")
}

func jobGet(g *globals, args []string) int {
	fs := flag.NewFlagSet("job get", flag.ContinueOnError)
	g.bind(fs)
	id := fs.Int("id", 0, "任务 id")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *id <= 0 {
		fmt.Fprintln(os.Stderr, "必须指定 --id")
		return exitUsage
	}
	c, err := g.client()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	j, err := c.jobByID(*id)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	if g.jsonOut {
		printJSON(j)
		return exitOK
	}
	state := "停止"
	if intField(j, "triggerStatus") == 1 {
		state = "运行中"
	}
	fmt.Printf("id: %s\n描述: %s\n执行器: group=%s\nHandler: %s\n参数: %s\nCron: %s\n状态: %s\n负责人: %s\n"+
		"路由策略: %s\n阻塞策略: %s\n错过策略: %s\n超时: %ss  重试: %s\n",
		valueString(j["id"]), valueString(j["jobDesc"]), valueString(j["jobGroup"]),
		valueString(j["executorHandler"]), valueString(j["executorParam"]), cronOf(j),
		state, valueString(j["author"]), valueString(j["executorRouteStrategy"]),
		valueString(j["executorBlockStrategy"]), valueString(j["misfireStrategy"]),
		valueString(j["executorTimeout"]), valueString(j["executorFailRetryCount"]))
	return exitOK
}

func jobCreate(g *globals, args []string) int {
	fs := flag.NewFlagSet("job create", flag.ContinueOnError)
	g.bind(fs)
	group := fs.Int("group", 0, "执行器 id（必填）")
	desc := fs.String("desc", "", "任务描述（必填）")
	cron := fs.String("cron", "", "cron 表达式（必填），如 0 0/5 * * * ?")
	handler := fs.String("handler", "", "executorHandler（必填）")
	param := fs.String("param", "", "执行参数")
	author := fs.String("author", "", "负责人（默认取当前环境配置的 author 或登录账号）")
	route := fs.String("route", "FIRST", "路由策略 FIRST/ROUND/RANDOM/...")
	block := fs.String("block", "SERIAL_EXECUTION", "阻塞策略")
	misfire := fs.String("misfire", "DO_NOTHING", "错过策略")
	execTimeout := fs.Int("exec-timeout", 0, "执行超时秒数，0 不限制")
	retry := fs.Int("retry", 0, "失败重试次数")
	apiVer := fs.String("api-version", "", "xxl-job API 版本 auto|2.2|2.3，默认取配置")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *group <= 0 || *desc == "" || *cron == "" || *handler == "" {
		fmt.Fprintln(os.Stderr, "必须指定 --group --desc --cron --handler")
		return exitUsage
	}
	c, err := g.client()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	if *apiVer != "" {
		c.apiVersion = *apiVer
	}
	ver := c.detectAPIVersion(nil)

	authorName := strings.TrimSpace(*author)
	if authorName == "" && c.profile != nil {
		authorName = firstNonEmpty(strings.TrimSpace(c.profile.Author), strings.TrimSpace(c.profile.Username))
	}
	if authorName == "" {
		fmt.Fprintln(os.Stderr, "未指定任务负责人：请传 --author，或执行 xxl config login / xxl config init 配置该环境的默认负责人")
		return exitUsage
	}

	form := url.Values{}
	form.Set("jobGroup", strconv.Itoa(*group))
	form.Set("jobDesc", *desc)
	form.Set("author", authorName)
	if ver == "2.2" {
		form.Set("jobCron", *cron)
	} else {
		form.Set("scheduleType", "CRON")
		form.Set("scheduleConf", *cron)
	}
	form.Set("glueType", "BEAN")
	form.Set("executorHandler", *handler)
	form.Set("executorParam", *param)
	form.Set("executorRouteStrategy", *route)
	form.Set("executorBlockStrategy", *block)
	form.Set("misfireStrategy", *misfire)
	form.Set("executorTimeout", strconv.Itoa(*execTimeout))
	form.Set("executorFailRetryCount", strconv.Itoa(*retry))
	form.Set("triggerStatus", "0")

	content, err := c.call("/jobinfo/add", form)
	if err != nil {
		fmt.Fprintf(os.Stderr, "创建失败: %v\n", err)
		return exitErr
	}
	id := strings.Trim(strings.TrimSpace(string(content)), `"`)
	fmt.Printf("创建成功，id=%s（默认停止状态）\n", id)
	fmt.Printf("启用: xxl job start --id %s\n", id)
	return exitOK
}

var jobFormFields = []string{
	"id", "jobGroup", "jobDesc", "author", "scheduleType", "scheduleConf", "jobCron",
	"glueType", "executorHandler", "executorParam", "executorRouteStrategy",
	"misfireStrategy", "executorBlockStrategy", "executorTimeout",
	"executorFailRetryCount", "childJobId", "alarmEmail",
}

func jobToForm(j map[string]any) url.Values {
	v := url.Values{}
	for _, k := range jobFormFields {
		if val, ok := j[k]; ok && val != nil {
			v.Set(k, valueString(val))
		}
	}
	return v
}

func jobUpdate(g *globals, args []string) int {
	fs := flag.NewFlagSet("job update", flag.ContinueOnError)
	g.bind(fs)
	id := fs.Int("id", 0, "任务 id")
	cron := fs.String("cron", "", "新的 cron 表达式")
	desc := fs.String("desc", "", "新的任务描述")
	handler := fs.String("handler", "", "新的 executorHandler")
	param := fs.String("param", "", "新的执行参数")
	author := fs.String("author", "", "新的负责人")
	route := fs.String("route", "", "新的路由策略")
	block := fs.String("block", "", "新的阻塞策略")
	misfire := fs.String("misfire", "", "新的错过策略")
	execTimeout := fs.Int("exec-timeout", -1, "执行超时秒数")
	retry := fs.Int("retry", -1, "失败重试次数")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *id <= 0 {
		fmt.Fprintln(os.Stderr, "必须指定 --id")
		return exitUsage
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	c, err := g.client()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	job, err := c.jobByID(*id)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	form := jobToForm(job)
	if set["cron"] {
		if _, hasSchedule := job["scheduleType"]; hasSchedule {
			form.Set("scheduleType", "CRON")
			form.Set("scheduleConf", *cron)
		} else {
			form.Set("jobCron", *cron)
		}
	}
	if set["desc"] {
		form.Set("jobDesc", *desc)
	}
	if set["handler"] {
		form.Set("executorHandler", *handler)
	}
	if set["param"] {
		form.Set("executorParam", *param)
	}
	if set["author"] {
		form.Set("author", *author)
	}
	if set["route"] {
		form.Set("executorRouteStrategy", *route)
	}
	if set["block"] {
		form.Set("executorBlockStrategy", *block)
	}
	if set["misfire"] {
		form.Set("misfireStrategy", *misfire)
	}
	if set["exec-timeout"] {
		form.Set("executorTimeout", strconv.Itoa(*execTimeout))
	}
	if set["retry"] {
		form.Set("executorFailRetryCount", strconv.Itoa(*retry))
	}
	if _, err := c.call("/jobinfo/update", form); err != nil {
		fmt.Fprintf(os.Stderr, "更新失败: %v\n", err)
		return exitErr
	}
	fmt.Printf("已更新 id=%d\n", *id)
	if intField(job, "triggerStatus") == 1 {
		fmt.Println("提示: 任务正在运行，若修改了 cron，建议 stop 再 start 让新配置生效")
	}
	return exitOK
}

func jobStartStop(g *globals, action string, args []string) int {
	fs := flag.NewFlagSet("job "+action, flag.ContinueOnError)
	g.bind(fs)
	id := fs.Int("id", 0, "任务 id")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *id <= 0 {
		fmt.Fprintln(os.Stderr, "必须指定 --id")
		return exitUsage
	}
	c, err := g.client()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	form := url.Values{"id": {strconv.Itoa(*id)}}
	if _, err := c.call("/jobinfo/"+action, form); err != nil {
		fmt.Fprintf(os.Stderr, "%s失败: %v\n", action, err)
		return exitErr
	}
	if action == "start" {
		fmt.Printf("已启动 id=%d\n", *id)
	} else {
		fmt.Printf("已停止 id=%d\n", *id)
	}
	return exitOK
}

func jobRemove(g *globals, args []string) int {
	fs := flag.NewFlagSet("job rm", flag.ContinueOnError)
	g.bind(fs)
	id := fs.Int("id", 0, "任务 id")
	yes := fs.Bool("yes", false, "确认删除（会连带删除历史日志）")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if *id <= 0 {
		fmt.Fprintln(os.Stderr, "必须指定 --id")
		return exitUsage
	}
	if !*yes {
		fmt.Fprintln(os.Stderr, "删除会连带删除该任务的历史日志和 GLUE 记录，确认后加 --yes")
		return exitUsage
	}
	c, err := g.client()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	form := url.Values{"id": {strconv.Itoa(*id)}}
	if _, err := c.call("/jobinfo/remove", form); err != nil {
		fmt.Fprintf(os.Stderr, "删除失败: %v\n", err)
		return exitErr
	}
	fmt.Printf("已删除 id=%d\n", *id)
	return exitOK
}
