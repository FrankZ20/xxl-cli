package main

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
)

func (c *Client) listGroups(start, length int, keyword string) (*pageData, error) {
	form := url.Values{}
	form.Set("start", strconv.Itoa(start))
	form.Set("length", strconv.Itoa(length))
	form.Set("appname", keyword)
	form.Set("title", keyword)
	return c.page("/jobgroup/pageList", form)
}

// groupTitles 返回执行器 id -> 标题，仅 console 模式会真正请求。
func (c *Client) groupTitles() map[int]string {
	if c.groupTitleCache != nil {
		return c.groupTitleCache
	}
	m := map[int]string{}
	if c.isConsole() {
		if p, err := c.listGroups(0, 1000, ""); err == nil {
			for _, grp := range p.Data {
				id := int(idField(grp))
				if id > 0 {
					m[id] = valueString(grp["title"])
				}
			}
		}
	}
	c.groupTitleCache = m
	return m
}

func cmdGroup(g *globals, args []string) int {
	if len(args) == 0 {
		fmt.Println("用法: xxl group list [--keyword 文本] [--limit 50] [--json]")
		return exitUsage
	}
	switch args[0] {
	case "list":
		return groupList(g, args[1:])
	default:
		fmt.Fprintf(os.Stderr, "未知 group 子命令 %q\n", args[0])
		return exitUsage
	}
}

func groupList(g *globals, args []string) int {
	fs := flag.NewFlagSet("group list", flag.ContinueOnError)
	g.bind(fs)
	keyword := fs.String("keyword", "", "按 appname 或标题过滤")
	limit := fs.Int("limit", 50, "最多显示条数")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	c, err := g.client()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	if !c.isConsole() {
		fmt.Fprintln(os.Stderr, "执行器列表走控制台接口，需要 profile 使用 --mode console")
		return exitErr
	}
	p, err := c.listGroups(0, *limit, *keyword)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitErr
	}
	if g.jsonOut {
		printJSON(p)
		return exitOK
	}
	if len(p.Data) == 0 {
		fmt.Println("没有匹配的执行器")
		return exitOK
	}
	for _, grp := range p.Data {
		mode := "自动注册"
		if intField(grp, "addressType") != 0 {
			mode = "手动录入"
		}
		fmt.Printf("%-4d %-30s %-24s %s\n",
			idField(grp),
			truncate(valueString(grp["appname"]), 30),
			truncate(valueString(grp["title"]), 24),
			mode)
	}
	fmt.Printf("共 %d 个执行器（recordsTotal=%d）\n", len(p.Data), p.RecordsTotal)
	return exitOK
}
