// Command genapidocs renders the OneBot action registry into docs/api.md. Run it
// whenever an action is added or changed; the doc is regenerated, never hand
// edited. The authoritative source stays internal/onebot/actions.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"obrt/internal/onebot/actions"
)

func main() {
	out := flag.String("out", "docs/api.md", "output markdown path, relative to the module root")
	flag.Parse()

	docs := actions.DescribeAll()
	dest := resolveOut(*out)
	if err := os.WriteFile(dest, []byte(render(docs)), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "genapidocs:", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "genapidocs: wrote %d actions to %s\n", len(docs), dest)
}

// resolveOut anchors a relative output path to the module root, so the command
// writes to the same file whether it runs from the repo root or from a package
// directory via go:generate.
func resolveOut(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	dir, err := os.Getwd()
	if err != nil {
		return path
	}
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return filepath.Join(d, path)
		}
		parent := filepath.Dir(d)
		if parent == d {
			return path
		}
	}
}

// render builds the whole document: header with a total and a category index,
// then one table per category. Actions stay sorted by name within each section.
func render(docs []actions.Doc) string {
	categories := categoryOrder(docs)
	var b strings.Builder

	fmt.Fprintf(&b, "# API 动作文档\n\n")
	fmt.Fprintf(&b, "本文件由 `cmd/genapidocs` 从 `internal/onebot/actions` 的动作注册表自动生成，请勿手动编辑。\n\n")
	fmt.Fprintf(&b, "接口总数：**%d**\n\n", len(docs))

	b.WriteString("## 分类导航\n\n")
	for _, c := range categories {
		fmt.Fprintf(&b, "- [%s](#%s)\n", c, slug(c))
	}
	b.WriteString("\n")

	for _, c := range categories {
		fmt.Fprintf(&b, "## %s\n\n", c)
		b.WriteString("| 接口名 | 参数 | 返回 | 说明 |\n")
		b.WriteString("| --- | --- | --- | --- |\n")
		for _, d := range docs {
			if d.Category != c {
				continue
			}
			name := d.Name
			if len(d.Aliases) > 0 {
				name += "（别名：" + strings.Join(d.Aliases, "、") + "）"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n",
				esc(name), renderParams(d.Params), esc(d.Returns), esc(d.Summary))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// categoryOrder returns the distinct categories in a stable order: CJK titles
// first (sorted), then ASCII ones, so the index reads naturally for a mostly
// Chinese API.
func categoryOrder(docs []actions.Doc) []string {
	seen := map[string]bool{}
	var cjk, ascii []string
	for _, d := range docs {
		if seen[d.Category] {
			continue
		}
		seen[d.Category] = true
		if isCJK(d.Category) {
			cjk = append(cjk, d.Category)
		} else {
			ascii = append(ascii, d.Category)
		}
	}
	sort.Strings(cjk)
	sort.Strings(ascii)
	return append(cjk, ascii...)
}

func isCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

// renderParams compacts a parameter list into name(type, required) desc lines
// joined by <br> so the table cell stays readable. An empty list renders "-".
func renderParams(params []actions.ParamDoc) string {
	if len(params) == 0 {
		return "-"
	}
	lines := make([]string, 0, len(params))
	for _, p := range params {
		req := "可选"
		if p.Required {
			req = "必填"
		}
		line := fmt.Sprintf("%s(%s, %s)", esc(p.Name), esc(p.Type), req)
		if p.Desc != "" {
			line += " " + esc(p.Desc)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "<br>")
}

// slug turns a section title into the anchor GitHub derives from it, keeping
// CJK, ASCII letters and digits.
func slug(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= 0x4e00 && r <= 0x9fff:
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// esc keeps one cell from breaking the table: escape the separator and collapse
// newlines, then trim so empty strings still render a placeholder.
func esc(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "<br>")
	if s == "" {
		return "-"
	}
	return s
}
