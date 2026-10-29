// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package dashmd

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"gopkg.in/yaml.v3"
)

// Meta is YAML front matter for a job dashboard Markdown page.
type Meta struct {
	Title      string `yaml:"title"`
	Kind       string `yaml:"kind"`
	TimeBar    any    `yaml:"timeBar"`
	List       string `yaml:"list"`
	ListLabel  string `yaml:"listLabel"`
	ErrorTitle string `yaml:"errorTitle"`
}

// Result is a compiled ES module plus parsed meta.
type Result struct {
	JavaScript string
	Meta       Meta
}

type block struct {
	kind string // "md" or "js"
	src  string
}

var (
	mdConverter = goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
		goldmark.WithRendererOptions(gmhtml.WithUnsafe()),
	)
	headingOpen  = regexp.MustCompile(`(?i)<h([1-5])\b`)
	headingClose = regexp.MustCompile(`(?i)</h([1-5])>`)
	placeholder  = regexp.MustCompile(`%%KIVE(\d+)%%`)

	convertMarkdownBody = func(src []byte, w *bytes.Buffer) error {
		return mdConverter.Convert(src, w)
	}

	markdownPageRunArgs = []string{
		"Plot",
		"display",
		"resize",
		"html",
		"card",
		"twoCol",
		"columns",
		"stat",
		"hrefTo",
		"link",
		"drill",
		"linkList",
		"instances",
		"job",
		"instance",
		"prom",
		"kiveJobSelector",
		"time",
		"emptyChart",
		"linePlot",
		"areaPlot",
		"formatCount",
		"formatPercent",
		"formatLatencyMs",
		"formatGB",
		"formatNetSpeed",
		"formatIops",
		"formatDiskThroughput",
		"href",
	}
)

// Compile turns a Framework-style Markdown dashboard into an ES module.
func Compile(source string) (Result, error) {
	meta, body, err := SplitFrontMatter(source)
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(meta.Kind) == "" {
		meta.Kind = "list"
	}
	blocks, err := tokenize(body)
	if err != nil {
		return Result{}, err
	}

	var imports []string
	var run bytes.Buffer
	firstMD := true
	for _, blk := range blocks {
		switch blk.kind {
		case "js":
			imp, rest := extractImports(blk.src)
			imports = append(imports, imp...)
			rest = strings.TrimSpace(rest)
			if rest == "" {
				continue
			}
			writeIndented(&run, compileJSCell(rest))
		case "md":
			src := blk.src
			if firstMD {
				src = stripMatchingH1(src, meta.Title)
			}
			if strings.TrimSpace(src) == "" {
				continue
			}
			firstMD = false
			js, err := compileMDBlock(src)
			if err != nil {
				return Result{}, err
			}
			if js != "" {
				writeIndented(&run, js)
			}
		}
	}

	js, err := emitModule(meta, imports, run.String())
	if err != nil {
		return Result{}, err
	}
	return Result{JavaScript: js, Meta: meta}, nil
}

// SplitFrontMatter parses optional YAML front matter.
func SplitFrontMatter(source string) (Meta, string, error) {
	src := strings.TrimPrefix(source, "\uFEFF")
	if !strings.HasPrefix(src, "---") {
		return Meta{}, src, nil
	}
	rest := src[3:]
	if len(rest) > 0 && rest[0] == '\n' {
		rest = rest[1:]
	} else if strings.HasPrefix(rest, "\r\n") {
		rest = rest[2:]
	} else {
		return Meta{}, src, nil
	}
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return Meta{}, "", fmt.Errorf("unclosed YAML front matter")
	}
	raw := rest[:end]
	body := rest[end+len("\n---"):]
	body = strings.TrimPrefix(body, "\r")
	body = strings.TrimPrefix(body, "\n")

	var meta Meta
	if err := yaml.Unmarshal([]byte(raw), &meta); err != nil {
		return Meta{}, "", fmt.Errorf("dashboard front matter: %w", err)
	}
	return meta, body, nil
}

// ParseMeta returns front-matter title/kind for hub listing (JS regex fallback is elsewhere).
func ParseMeta(source, fallbackSlug string) (title, kind string) {
	meta, _, err := SplitFrontMatter(source)
	title = fallbackSlug
	if err != nil {
		return title, ""
	}
	if strings.TrimSpace(meta.Title) != "" {
		title = strings.TrimSpace(meta.Title)
	}
	kind = strings.TrimSpace(meta.Kind)
	return title, kind
}

func tokenize(src string) ([]block, error) {
	lines := splitKeepEnd(src)
	var out []block
	var md strings.Builder
	flushMD := func() {
		if md.Len() == 0 {
			return
		}
		out = append(out, block{kind: "md", src: md.String()})
		md.Reset()
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimRight(line, "\r\n")
		fence, info, ok := openingFence(trimmed)
		if !ok {
			md.WriteString(line)
			continue
		}
		var body strings.Builder
		closed := false
		for j := i + 1; j < len(lines); j++ {
			inner := strings.TrimRight(lines[j], "\r\n")
			if closingFence(inner, fence) {
				i = j
				closed = true
				break
			}
			body.WriteString(lines[j])
			i = j
		}
		if !closed {
			return nil, fmt.Errorf("unclosed code fence")
		}
		lang := strings.ToLower(strings.TrimSpace(info))
		if lang == "js" || lang == "javascript" {
			flushMD()
			out = append(out, block{kind: "js", src: body.String()})
			continue
		}
		md.WriteString(trimmed)
		md.WriteByte('\n')
		md.WriteString(body.String())
		md.WriteString(fence)
		md.WriteByte('\n')
	}
	flushMD()
	return out, nil
}

func openingFence(line string) (fence, info string, ok bool) {
	n := 0
	for n < len(line) && line[n] == '`' {
		n++
	}
	if n < 3 {
		return "", "", false
	}
	return line[:n], strings.TrimSpace(line[n:]), true
}

func closingFence(line, open string) bool {
	if !strings.HasPrefix(line, open) {
		return false
	}
	rest := strings.TrimSpace(line[len(open):])
	return rest == "" || strings.Trim(rest, "`") == ""
}

func splitKeepEnd(s string) []string {
	if s == "" {
		return nil
	}
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}

func extractImports(src string) (imports []string, rest string) {
	remaining := src
	for {
		s := strings.TrimLeft(remaining, " \t\r\n")
		s = trimLeadingComments(s)
		s = strings.TrimLeft(s, " \t\r\n")
		if !strings.HasPrefix(s, "import ") && !strings.HasPrefix(s, "import\t") && !strings.HasPrefix(s, "import\n") {
			return imports, s
		}
		end := indexSemicolon(s)
		if end < 0 {
			return imports, remaining
		}
		imports = append(imports, strings.TrimSpace(s[:end+1]))
		remaining = s[end+1:]
	}
}

func trimLeadingComments(s string) string {
	for {
		s = strings.TrimLeft(s, " \t\r\n")
		switch {
		case strings.HasPrefix(s, "//"):
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = s[i+1:]
				continue
			}
			return ""
		case strings.HasPrefix(s, "/*"):
			if i := strings.Index(s, "*/"); i >= 0 {
				s = s[i+2:]
				continue
			}
			return s
		default:
			return s
		}
	}
}

func indexSemicolon(s string) int {
	inStr := byte(0)
	esc := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr != 0 {
			if esc {
				esc = false
				continue
			}
			if c == '\\' {
				esc = true
				continue
			}
			if c == inStr {
				inStr = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			inStr = c
			continue
		}
		if c == ';' {
			return i
		}
	}
	return -1
}

func compileJSCell(src string) string {
	if isExpression(src) {
		return "display(\n" + indent(src, "  ") + "\n);"
	}
	return strings.TrimRight(src, " \t") + "\n"
}

func isExpression(src string) bool {
	s := strings.TrimSpace(trimLeadingComments(src))
	if s == "" {
		return false
	}
	prefixes := []string{
		"const ", "let ", "var ", "function ", "async function ", "class ",
		"import ", "export ", "if ", "if(", "for ", "for(", "while ", "while(",
		"switch ", "try ", "return ", "throw ",
	}
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return false
		}
	}
	return true
}

// validatePlaceholderIndex is overridden in tests to exercise compileMDBlock errors.
var validatePlaceholderIndex = func(n, exprLen int) error {
	if n < 0 || n >= exprLen {
		return fmt.Errorf("interpolation placeholder out of range")
	}
	return nil
}

func compileMDBlock(src string) (string, error) {
	statics, exprs, err := splitInterpolations(src)
	if err != nil {
		return "", err
	}
	var withPH strings.Builder
	for i, st := range statics {
		withPH.WriteString(st)
		if i < len(exprs) {
			withPH.WriteString("%%KIVE")
			withPH.WriteString(strconv.Itoa(i))
			withPH.WriteString("%%")
		}
	}
	var buf bytes.Buffer
	if err := convertMarkdownBody([]byte(withPH.String()), &buf); err != nil {
		return "", fmt.Errorf("markdown: %w", err)
	}
	html := shiftHeadings(buf.String())
	parts := placeholder.Split(html, -1)
	matches := placeholder.FindAllStringSubmatch(html, -1)

	var out strings.Builder
	out.WriteString("display(html`")
	for i, part := range parts {
		out.WriteString(escapeTemplate(part))
		if i < len(matches) {
			n, _ := strconv.Atoi(matches[i][1])
			if err := validatePlaceholderIndex(n, len(exprs)); err != nil {
				return "", err
			}
			out.WriteString("${")
			out.WriteString(exprs[n])
			out.WriteString("}")
		}
	}
	out.WriteString("`);")
	return out.String(), nil
}

func splitInterpolations(src string) (statics, exprs []string, err error) {
	var static strings.Builder
	i := 0
	for i < len(src) {
		if src[i] == '$' && i+1 < len(src) && src[i+1] == '{' {
			statics = append(statics, static.String())
			static.Reset()
			expr, next, ierr := readInterp(src, i+2)
			if ierr != nil {
				return nil, nil, ierr
			}
			exprs = append(exprs, strings.TrimSpace(expr))
			i = next
			continue
		}
		static.WriteByte(src[i])
		i++
	}
	statics = append(statics, static.String())
	return statics, exprs, nil
}

func readInterp(src string, start int) (string, int, error) {
	depth := 1
	inStr := byte(0)
	esc := false
	for i := start; i < len(src); i++ {
		c := src[i]
		if inStr != 0 {
			if esc {
				esc = false
				continue
			}
			if c == '\\' {
				esc = true
				continue
			}
			if c == inStr {
				inStr = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			inStr = c
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[start:i], i + 1, nil
			}
		}
	}
	return "", 0, fmt.Errorf("unclosed ${…} interpolation")
}

func stripMatchingH1(src, title string) string {
	trim := strings.TrimLeft(src, " \t\r\n")
	if !strings.HasPrefix(trim, "# ") {
		return src
	}
	line, rest, found := strings.Cut(trim, "\n")
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimRight(line, "\r"), "# "))
	if title == "" || strings.EqualFold(text, title) {
		if !found {
			return ""
		}
		return strings.TrimLeft(rest, "\r\n")
	}
	return src
}

func shiftHeadings(html string) string {
	html = headingClose.ReplaceAllStringFunc(html, func(m string) string {
		n := headingClose.FindStringSubmatch(m)
		lvl, _ := strconv.Atoi(n[1])
		return fmt.Sprintf("</h%d>", lvl+1)
	})
	html = headingOpen.ReplaceAllStringFunc(html, func(m string) string {
		n := headingOpen.FindStringSubmatch(m)
		lvl, _ := strconv.Atoi(n[1])
		return strings.Replace(m, n[0][:2]+n[1], fmt.Sprintf("<h%d", lvl+1), 1)
	})
	return html
}

func escapeTemplate(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "`", "\\`")
	s = strings.ReplaceAll(s, "${", "\\${")
	return s
}

func indent(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			lines[i] = ""
			continue
		}
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}

func writeIndented(b *bytes.Buffer, src string) {
	if strings.TrimSpace(src) == "" {
		return
	}
	b.WriteString(indent(strings.TrimRight(src, "\n"), "      "))
	b.WriteByte('\n')
}

func emitModule(meta Meta, imports []string, runBody string) (string, error) {
	title := strings.TrimSpace(meta.Title)
	kind := strings.TrimSpace(meta.Kind)
	if kind == "" {
		kind = "list"
	}
	errorTitle := strings.TrimSpace(meta.ErrorTitle)
	if errorTitle == "" {
		errorTitle = "Could not load dashboard"
	}
	list := strings.TrimSpace(meta.List)
	listLabel := strings.TrimSpace(meta.ListLabel)
	if listLabel == "" && list != "" {
		listLabel = list
	}

	timeBarJS, err := timeBarLiteral(meta.TimeBar)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	seen := map[string]bool{}
	for _, imp := range imports {
		if seen[imp] {
			continue
		}
		seen[imp] = true
		b.WriteString(imp)
		b.WriteByte('\n')
	}
	if len(imports) > 0 {
		b.WriteByte('\n')
	}
	b.WriteString("export const meta = { title: ")
	b.WriteString(strconv.Quote(title))
	b.WriteString(", kind: ")
	b.WriteString(strconv.Quote(kind))
	b.WriteString(" };\n\n")
	b.WriteString("export default async function render(ctx) {\n")
	b.WriteString("  const retry = () => render(ctx);\n")
	if strings.EqualFold(kind, "detail") {
		b.WriteString("  const listSlug = ")
		b.WriteString(strconv.Quote(list))
		b.WriteString(";\n")
		b.WriteString("  const listHref = listSlug ? ctx.href.plugin(ctx.job, listSlug) : ctx.href.monitoring;\n")
		b.WriteString("  const listLabel = ")
		b.WriteString(strconv.Quote(listLabel))
		b.WriteString(" || \"Dashboards\";\n")
		b.WriteString("  if (!ctx.instance) {\n")
		b.WriteString("    ctx.fail(\"Missing instance\", `Open a node from the ${listLabel} list.`, {\n")
		b.WriteString("      backHref: listHref,\n")
		b.WriteString("      backLabel: listLabel,\n")
		b.WriteString("    });\n")
		b.WriteString("    return;\n")
		b.WriteString("  }\n")
		b.WriteString("  if (!(await ctx.requirePrometheus({ retry, backHref: listHref, backLabel: listLabel, errorTitle: ")
		b.WriteString(strconv.Quote(errorTitle))
		b.WriteString(" }))) return;\n")
	} else {
		b.WriteString("  if (!(await ctx.requirePrometheus({ retry, errorTitle: ")
		b.WriteString(strconv.Quote(errorTitle))
		b.WriteString(" }))) return;\n")
	}
	b.WriteString("  await ctx.kit.runMarkdownPage(ctx, {\n")
	b.WriteString("    timeBar: ")
	b.WriteString(timeBarJS)
	b.WriteString(",\n")
	b.WriteString("    kind: ")
	b.WriteString(strconv.Quote(kind))
	b.WriteString(",\n")
	b.WriteString("    list: ")
	b.WriteString(strconv.Quote(list))
	b.WriteString(",\n")
	b.WriteString("    listLabel: ")
	b.WriteString(strconv.Quote(listLabel))
	b.WriteString(",\n")
	b.WriteString("    page: { title: ")
	b.WriteString(strconv.Quote(title))
	b.WriteString(" },\n")
	b.WriteString("    run: async ({ ")
	b.WriteString(strings.Join(markdownPageRunArgs, ", "))
	b.WriteString(" }) => {\n")
	if strings.TrimSpace(runBody) == "" {
		b.WriteString("      void ")
		b.WriteString(strings.Join(markdownPageRunArgs, "; void "))
		b.WriteString(";\n")
	} else {
		b.WriteString(runBody)
		if !strings.HasSuffix(runBody, "\n") {
			b.WriteByte('\n')
		}
	}
	b.WriteString("    },\n")
	b.WriteString("  });\n")
	b.WriteString("}\n")
	return b.String(), nil
}

func timeBarLiteral(v any) (string, error) {
	if v == nil {
		return strconv.Quote("15m"), nil
	}
	switch t := v.(type) {
	case bool:
		if !t {
			return "false", nil
		}
		return strconv.Quote("15m"), nil
	case string:
		if t == "" {
			return strconv.Quote("15m"), nil
		}
		return strconv.Quote(t), nil
	default:
		return "", fmt.Errorf("timeBar must be a duration string or false")
	}
}
