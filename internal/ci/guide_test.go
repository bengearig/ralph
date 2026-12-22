package ci

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/bengearig/ralph/internal/names"
)

const (
	guideDir   = "docs/guide"
	guideIndex = "README.md"
)

var (
	mdFence      = regexp.MustCompile("^(?:[-*+]\\s+|\\d+[.)]\\s+)?(`{3,}|~{3,})(.*)$")
	mdHeading    = regexp.MustCompile(`^#{1,6}(?:\s+|$)`)
	mdBlockStart = regexp.MustCompile(`^(?:#{1,6}(?:\s|$)|[-*+]\s|\d+[.)]\s|\|)`)
	mdInlineLink = regexp.MustCompile(`\]\(\s*(<[^<>\n]*>|(?:[^()\s]|\([^()\s]*\))*)(?:\s+(?:"[^"]*"|'[^']*'))?\s*\)`)
	mdDefinition = regexp.MustCompile(`^\[([^\]^][^\]]*)\]:\s*(<[^<>]*>|\S+)`)
	mdReference  = regexp.MustCompile(`\[([^\[\]]+)\](?:\[([^\[\]]*)\])?`)
	mdLinkText   = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	urlScheme    = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9+.-]+:|//)`)
	slashCommand = regexp.MustCompile(`/` + names.CommandNamespace + `:([A-Za-z0-9][A-Za-z0-9_-]*)`)
)

type guideProblem struct {
	file string
	line int
	msg  string
}

func (p guideProblem) String() string { return fmt.Sprintf("%s:%d: %s", p.file, p.line, p.msg) }

// mdText is a piece of a markdown file and the line it starts on.
type mdText struct {
	line int
	text string
}

type mdFile struct {
	front    []string
	code     []mdText // lines of fenced blocks, continuations joined
	spans    []mdText // inline code spans
	links    []mdText // targets of rendered links, in document order
	defs     []mdText // targets of reference definitions
	dangling []mdText // references with no definition
	prose    []mdText // blocks with code spans blanked
	anchors  map[string]bool
}

func parseMarkdown(data []byte) mdFile {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	md := mdFile{anchors: map[string]bool{}}
	start := 0
	if len(lines) > 0 && lines[0] == "---" {
		if end := slices.Index(lines[1:], "---"); end >= 0 {
			md.front = lines[1 : end+1]
			start = end + 2
		}
	}

	var (
		block     []string
		blockLine int
		fence     string
		joined    mdText
		headings  []string
		blocks    []mdText
	)
	flush := func() {
		if len(block) > 0 {
			blocks = append(blocks, mdText{blockLine, strings.Join(block, "\n")})
		}
		block = nil
	}
	flushCode := func() {
		if joined.line != 0 {
			md.code = append(md.code, joined)
		}
		joined = mdText{}
	}
	for i := start; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		for strings.HasPrefix(line, ">") {
			line = strings.TrimSpace(line[1:])
		}
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				flushCode()
				fence = ""
				continue
			}
			if joined.line == 0 {
				joined.line = i + 1
			}
			if rest, ok := strings.CutSuffix(line, `\`); ok {
				joined.text += rest + " "
				continue
			}
			joined.text += line
			flushCode()
			continue
		}
		if m := mdFence.FindStringSubmatch(line); m != nil && (m[1][0] == '~' || !strings.Contains(m[2], "`")) {
			flush()
			fence = m[1]
			continue
		}
		if line == "" || mdBlockStart.MatchString(line) || mdDefinition.MatchString(line) {
			flush()
		}
		if line == "" {
			continue
		}
		if len(block) == 0 {
			blockLine = i + 1
		}
		block = append(block, line)
		if h := mdHeading.FindString(line); h != "" {
			headings = append(headings, line[len(h):])
			flush()
		}
	}
	flush()
	flushCode()

	for _, h := range headings {
		slug := headingSlug(h)
		unique := slug
		for n := 1; md.anchors[unique]; n++ {
			unique = fmt.Sprintf("%s-%d", slug, n)
		}
		md.anchors[unique] = true
	}

	defs := map[string]string{}
	for _, b := range blocks {
		masked, spans := codeSpans(b)
		md.spans = append(md.spans, spans...)
		md.prose = append(md.prose, mdText{b.line, masked})
		if m := mdDefinition.FindStringSubmatch(masked); m != nil {
			defs[strings.ToLower(m[1])] = m[2]
			md.defs = append(md.defs, mdText{b.line, m[2]})
		}
	}
	for _, b := range md.prose {
		if mdDefinition.MatchString(b.text) {
			continue
		}
		type found struct {
			at     int
			target string
		}
		var links []found
		for _, m := range mdInlineLink.FindAllStringSubmatchIndex(b.text, -1) {
			links = append(links, found{m[0], b.text[m[2]:m[3]]})
		}
		for _, m := range mdReference.FindAllStringSubmatchIndex(b.text, -1) {
			if m[1] < len(b.text) && b.text[m[1]] == '(' {
				continue
			}
			full := m[4] >= 0
			label := b.text[m[2]:m[3]]
			if full && m[5] > m[4] {
				label = b.text[m[4]:m[5]]
			}
			if target, ok := defs[strings.ToLower(label)]; ok {
				links = append(links, found{m[0], target})
			} else if full && !strings.HasPrefix(label, "^") {
				md.dangling = append(md.dangling, mdText{b.line + strings.Count(b.text[:m[0]], "\n"), label})
			}
		}
		slices.SortStableFunc(links, func(a, b found) int { return cmp.Compare(a.at, b.at) })
		for _, l := range links {
			md.links = append(md.links, mdText{b.line + strings.Count(b.text[:l.at], "\n"), l.target})
		}
	}
	return md
}

// codeSpans returns the block with its inline code blanked, and the spans' contents.
func codeSpans(b mdText) (string, []mdText) {
	masked := []byte(b.text)
	var spans []mdText
	run := func(i int) int {
		n := 0
		for i+n < len(b.text) && b.text[i+n] == '`' {
			n++
		}
		return n
	}
	for i := 0; i < len(b.text); i++ {
		if b.text[i] == '\\' {
			i++
			continue
		}
		n := run(i)
		if n == 0 {
			continue
		}
		end := -1
		for j := i + n; j < len(b.text); j++ {
			if m := run(j); m == n {
				end = j
				break
			} else if m > 0 {
				j += m - 1
			}
		}
		if end < 0 {
			i += n - 1
			continue
		}
		content := strings.ReplaceAll(b.text[i+n:end], "\n", " ")
		if strings.HasPrefix(b.text, "|") {
			content = strings.ReplaceAll(content, `\|`, "|")
		}
		spans = append(spans, mdText{b.line + strings.Count(b.text[:i], "\n"), strings.TrimSpace(content)})
		for j := i; j < end+n; j++ {
			if masked[j] != '\n' {
				masked[j] = ' '
			}
		}
		i = end + n - 1
	}
	return string(masked), spans
}

// headingSlug is the anchor GitHub gives a heading.
func headingSlug(heading string) string {
	text := mdLinkText.ReplaceAllString(strings.TrimRight(strings.TrimSpace(heading), "# "), "$1")
	var slug strings.Builder
	for _, r := range strings.ToLower(text) {
		switch {
		case r == ' ':
			slug.WriteByte('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r):
			slug.WriteRune(r)
		}
	}
	return slug.String()
}

type guidePage struct {
	mdFile
	path        string // slash separated, relative to the repository root
	order       int
	hasOrder    bool
	placeholder bool
}

type guide struct {
	root  string
	dirs  []string
	pages map[string]*guidePage
}

func loadGuide(t *testing.T, root string) (*guide, []guideProblem) {
	t.Helper()
	g := &guide{root: root, pages: map[string]*guidePage{}}
	var problems []guideProblem
	err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(guideDir)), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			g.dirs = append(g.dirs, rel)
			return nil
		}
		if path.Ext(rel) != ".md" {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		page := &guidePage{mdFile: parseMarkdown(data), path: rel}
		problems = append(problems, page.readFrontMatter()...)
		g.pages[rel] = page
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return g, []guideProblem{{guideDir, 1, "the guide does not exist; create " + path.Join(guideDir, guideIndex)}}
	}
	if err != nil {
		t.Fatal(err)
	}
	return g, problems
}

func (p *guidePage) readFrontMatter() []guideProblem {
	problem := func(msg string) []guideProblem { return []guideProblem{{p.path, 1, msg}} }
	if p.front == nil {
		return problem("no front matter; start the page with `---`, `title:`, `order:` and `---` lines")
	}
	var front map[string]any
	if err := yaml.Unmarshal([]byte(strings.Join(p.front, "\n")), &front); err != nil {
		return problem(fmt.Sprintf("front matter is not valid YAML; fix it: %v", err))
	}
	var problems []guideProblem
	if title, ok := front["title"].(string); !ok || strings.TrimSpace(title) == "" {
		problems = append(problems, problem("front matter has no title; add `title:` with the page's name")...)
	}
	if order, ok := front["order"].(int); ok && order >= 0 {
		p.order, p.hasOrder = order, true
	} else {
		problems = append(problems, problem("front matter has no whole-number order; add `order:` with the page's position")...)
	}
	if v, present := front["placeholder"]; present {
		flag, ok := v.(bool)
		if !ok {
			problems = append(problems, problem("placeholder is not true or false; write `placeholder: true` or remove the key")...)
		}
		p.placeholder = flag
	}
	return problems
}

func (g *guide) sortedPages() []*guidePage {
	pages := make([]*guidePage, 0, len(g.pages))
	for _, p := range g.pages {
		pages = append(pages, p)
	}
	slices.SortFunc(pages, func(a, b *guidePage) int { return strings.Compare(a.path, b.path) })
	return pages
}

// siblings are the pages that share a folder's numbering: its pages and its subfolders' indexes.
func (g *guide) siblings(dir string) []*guidePage {
	var out []*guidePage
	for _, p := range g.sortedPages() {
		parent := path.Dir(p.path)
		isIndex := path.Base(p.path) == guideIndex
		if (parent == dir && !isIndex) || (isIndex && path.Dir(parent) == dir) {
			out = append(out, p)
		}
	}
	return out
}

// linkTarget resolves a relative link from a page; external links report false.
func linkTarget(from, link string) (file, anchor string, local bool) {
	link = strings.TrimSuffix(strings.TrimPrefix(link, "<"), ">")
	if urlScheme.MatchString(link) {
		return "", "", false
	}
	file, anchor, _ = strings.Cut(link, "#")
	if unescaped, err := url.PathUnescape(file); err == nil {
		file = unescaped
	}
	if unescaped, err := url.PathUnescape(anchor); err == nil {
		anchor = unescaped
	}
	switch {
	case file == "":
		file = from
	case !path.IsAbs(file):
		file = path.Join(path.Dir(from), file)
	}
	return file, anchor, true
}

func (g *guide) checkStructure() []guideProblem {
	var problems []guideProblem
	root := path.Join(guideDir, guideIndex)
	if p, ok := g.pages[root]; ok && p.hasOrder && p.order != 0 {
		problems = append(problems, guideProblem{root, 1, "the guide's entry page has order 0; set `order: 0`"})
	}
	for _, dir := range g.dirs {
		indexPath := path.Join(dir, guideIndex)
		index, ok := g.pages[indexPath]
		if !ok {
			problems = append(problems, guideProblem{indexPath, 1, "folder has no " + guideIndex + "; add an index that lists its pages"})
		}
		siblings := g.siblings(dir)
		orders := map[int]string{}
		for _, s := range siblings {
			if !s.hasOrder {
				continue
			}
			if s.order == 0 {
				problems = append(problems, guideProblem{s.path, 1, "order 0 is the entry page's; number siblings from 1"})
			}
			if other, taken := orders[s.order]; taken {
				problems = append(problems, guideProblem{s.path, 1, fmt.Sprintf("duplicate order %d, also used by %s; give each sibling its own", s.order, other)})
				continue
			}
			orders[s.order] = s.path
		}
		if index == nil {
			continue
		}
		type listing struct {
			page     *guidePage
			at, line int
		}
		var listed []listing
		for _, s := range siblings {
			at := slices.IndexFunc(index.links, func(l mdText) bool {
				file, _, local := linkTarget(indexPath, l.text)
				return local && file == s.path
			})
			if at < 0 {
				rel := strings.TrimPrefix(s.path, dir+"/")
				problems = append(problems, guideProblem{indexPath, 1, fmt.Sprintf("does not list %s; add a link to %s", s.path, rel)})
				continue
			}
			if s.hasOrder {
				listed = append(listed, listing{s, at, index.links[at].line})
			}
		}
		slices.SortFunc(listed, func(a, b listing) int { return cmp.Compare(a.at, b.at) })
		for i := 1; i < len(listed); i++ {
			if prev, next := listed[i-1].page, listed[i].page; next.order < prev.order {
				problems = append(problems, guideProblem{indexPath, listed[i].line,
					fmt.Sprintf("%s (order %d) is listed after %s (order %d); first link the pages in ascending order", next.path, next.order, prev.path, prev.order)})
			}
		}
	}
	return problems
}

func (g *guide) checkLinks(t *testing.T) []guideProblem {
	t.Helper()
	var problems []guideProblem
	anchors := map[string]map[string]bool{}
	for _, p := range g.sortedPages() {
		for _, d := range p.dangling {
			problems = append(problems, guideProblem{p.path, d.line, fmt.Sprintf("reference %q has no definition; add `[%s]: <target>`", d.text, d.text)})
		}
		links := slices.Concat(p.links, p.defs)
		slices.SortStableFunc(links, func(a, b mdText) int { return cmp.Compare(a.line, b.line) })
		reported := map[mdText]bool{}
		for _, l := range links {
			file, anchor, local := linkTarget(p.path, l.text)
			if !local || reported[l] {
				continue
			}
			reported[l] = true
			broken := func(why string) {
				problems = append(problems, guideProblem{p.path, l.line, fmt.Sprintf("broken link %q: %s", l.text, why)})
			}
			if path.IsAbs(file) || file == ".." || strings.HasPrefix(file, "../") {
				broken("use a relative path inside the repository")
				continue
			}
			info, err := os.Stat(filepath.Join(g.root, filepath.FromSlash(file)))
			if err != nil {
				broken(file + " does not exist; fix the path")
				continue
			}
			if anchor == "" {
				continue
			}
			if info.IsDir() {
				file = path.Join(file, guideIndex)
			}
			if path.Ext(file) != ".md" {
				continue
			}
			if anchors[file] == nil {
				data, err := os.ReadFile(filepath.Join(g.root, filepath.FromSlash(file)))
				if errors.Is(err, fs.ErrNotExist) {
					broken(file + " does not exist; fix the path")
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				anchors[file] = parseMarkdown(data).anchors
			}
			if !anchors[file][anchor] {
				broken(fmt.Sprintf("%s has no heading with anchor #%s; use a heading's anchor", file, anchor))
			}
		}
	}
	return problems
}

// snippets are the places a page can show a command.
func (p *guidePage) snippets() []mdText { return slices.Concat(p.code, p.spans) }

// slashCommands finds /ralph:name anywhere in the body, in code or not.
func (p *guidePage) slashCommands() []mdText {
	var found []mdText
	for _, t := range slices.Concat(p.code, p.spans, p.prose) {
		for _, m := range slashCommand.FindAllStringSubmatchIndex(t.text, -1) {
			found = append(found, mdText{t.line + strings.Count(t.text[:m[0]], "\n"), t.text[m[2]:m[3]]})
		}
	}
	return found
}

func (g *guide) checkSlashCommands() []guideProblem {
	var problems []guideProblem
	for _, p := range g.sortedPages() {
		for _, c := range p.slashCommands() {
			file := path.Join(".claude", "commands", names.CommandNamespace, c.text+".md")
			if _, err := os.Stat(filepath.Join(g.root, filepath.FromSlash(file))); err != nil {
				problems = append(problems, guideProblem{p.path, c.line,
					fmt.Sprintf("there is no slash command /%s:%s (no %s); name an existing one", names.CommandNamespace, c.text, file)})
			}
		}
	}
	return problems
}

func (g *guide) checkPlaceholders() []guideProblem {
	var problems []guideProblem
	for _, p := range g.sortedPages() {
		if !p.placeholder {
			continue
		}
		report := func(line int, command string) {
			problems = append(problems, guideProblem{p.path, line,
				fmt.Sprintf("placeholder page names the command %q; remove it, or remove `placeholder: true` if the page is written", command)})
		}
		for _, s := range p.snippets() {
			for _, args := range ralphCalls(s.text) {
				if len(args) > 0 {
					report(s.line, names.Binary+" "+strings.Join(args, " "))
				}
			}
		}
		for _, c := range p.slashCommands() {
			report(c.line, "/"+names.CommandNamespace+":"+c.text)
		}
	}
	return problems
}

func (g *guide) checkCommands(t *testing.T, help *cliHelp) []guideProblem {
	t.Helper()
	var problems []guideProblem
	for _, p := range g.sortedPages() {
		for _, s := range p.snippets() {
			for _, args := range ralphCalls(s.text) {
				found, err := help.check(args)
				if err != nil {
					t.Fatal(err)
				}
				for _, msg := range found {
					problems = append(problems, guideProblem{p.path, s.line, msg})
				}
			}
		}
	}
	return problems
}

func reportGuideProblems(t *testing.T, problems []guideProblem) {
	t.Helper()
	for _, p := range problems {
		t.Error(p)
	}
}

func TestGuideStructure(t *testing.T) {
	t.Parallel()
	g, problems := loadGuide(t, repoRoot(t))
	reportGuideProblems(t, slices.Concat(problems, g.checkStructure(), g.checkLinks(t), g.checkSlashCommands()))
}

func TestGuidePlaceholders(t *testing.T) {
	t.Parallel()
	g, _ := loadGuide(t, repoRoot(t))
	reportGuideProblems(t, g.checkPlaceholders())
}

func TestGuideCommands(t *testing.T) {
	t.Parallel()
	skipCommandCheck(t)
	g, _ := loadGuide(t, repoRoot(t))
	reportGuideProblems(t, g.checkCommands(t, newCLIHelp(t)))
}

func guideFixturePage(order int, body string) string {
	return fmt.Sprintf("---\ntitle: Page\norder: %d\n---\n%s", order, body)
}

func writeGuideFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// wantGuideProblems matches each problem, in order, against the start and a part of its text.
func wantGuideProblems(t *testing.T, got []guideProblem, want [][2]string) {
	t.Helper()
	ok := len(got) == len(want)
	for i := 0; ok && i < len(got); i++ {
		s := got[i].String()
		ok = strings.HasPrefix(s, want[i][0]+": ") && strings.Contains(s, want[i][1])
	}
	if !ok {
		t.Errorf("problems = %q, want %q", got, want)
	}
}

func TestGuideStructureChecks(t *testing.T) {
	t.Parallel()
	const (
		index = "docs/guide/README.md"
		one   = "docs/guide/one.md"
		two   = "docs/guide/two.md"
		sub   = "docs/guide/sub/README.md"
	)
	both := guideFixturePage(0, "[One](one.md) [Two](two.md)\n")
	cases := []struct {
		name  string
		files map[string]string
		want  [][2]string
	}{
		{"well formed", map[string]string{
			index: guideFixturePage(0, strings.Join([]string{
				"# Guide",
				"[One](one.md#a-b-and-c_d) then [again](one.md#twice-1), [Two][2] and",
				"[Sub](sub/README.md \"title\"), [web](https://example.com/x#y), [mail](mailto:a@b.c).",
				"[outside](../other.md) [folder](sub) [here](#guide)",
				"`[not](a-link.md)` and /ralph:status",
				"```md",
				"[not](a-link.md)",
				"# not a heading",
				"```",
				"[2]: two.md",
			}, "\n")),
			one:                                guideFixturePage(1, "## A, `b` and c_d?\n\n## Twice\n\n## Twice\n"),
			two:                                guideFixturePage(2, ""),
			sub:                                guideFixturePage(3, "[Up](../README.md)\n"),
			"docs/other.md":                    "# Other\n",
			".claude/commands/ralph/status.md": "",
		}, nil},
		{"no guide", map[string]string{"docs/other.md": ""},
			[][2]string{{"docs/guide:1", "the guide does not exist"}}},
		{"missing index", map[string]string{index: guideFixturePage(0, ""), "docs/guide/sub/page.md": guideFixturePage(1, "")},
			[][2]string{{sub + ":1", "folder has no README.md"}}},
		{"missing front matter", map[string]string{index: both, one: "# One\n", two: guideFixturePage(2, "")},
			[][2]string{{one + ":1", "no front matter"}}},
		{"missing title and order", map[string]string{index: both, one: "---\ntitle: \"\"\n---\n", two: guideFixturePage(2, "")},
			[][2]string{{one + ":1", "no title"}, {one + ":1", "no whole-number order"}}},
		{"order not a whole number", map[string]string{index: both, one: "---\ntitle: a\norder: 1.5\n---\n", two: guideFixturePage(2, "")},
			[][2]string{{one + ":1", "no whole-number order"}}},
		{"entry page order", map[string]string{index: guideFixturePage(1, "")},
			[][2]string{{index + ":1", "order 0"}}},
		{"sibling order zero", map[string]string{index: both, one: guideFixturePage(0, ""), two: guideFixturePage(2, "")},
			[][2]string{{one + ":1", "number siblings from 1"}}},
		{"duplicate order", map[string]string{index: both, one: guideFixturePage(1, ""), two: guideFixturePage(1, "")},
			[][2]string{{two + ":1", "duplicate order 1"}}},
		{"duplicate order with a subfolder", map[string]string{
			index: guideFixturePage(0, "[One](one.md) [Sub](sub/README.md)"), one: guideFixturePage(1, ""), sub: guideFixturePage(1, ""),
		}, [][2]string{{sub + ":1", "duplicate order 1"}}},
		{"unlisted page and subfolder", map[string]string{index: guideFixturePage(0, "`[One](one.md)`"), one: guideFixturePage(1, ""), sub: guideFixturePage(2, "")},
			[][2]string{{index + ":1", "add a link to one.md"}, {index + ":1", "add a link to sub/README.md"}}},
		{"wrong listing order", map[string]string{
			index: guideFixturePage(0, "[Two](two.md)\n[One](one.md)\n"), one: guideFixturePage(1, ""), two: guideFixturePage(2, ""),
		}, [][2]string{{index + ":6", "one.md (order 1) is listed after"}}},
		{"broken links", map[string]string{index: guideFixturePage(0, "text\n[a](gone.md) ![b](gone.png)\n[c](../../../x.md) [d](/docs)\n\n[e][nowhere]\n\n[f]: lost.md\n")},
			[][2]string{
				{index + ":9", "has no definition"},
				{index + ":6", "docs/guide/gone.md does not exist"},
				{index + ":6", "docs/guide/gone.png does not exist"},
				{index + ":7", "inside the repository"},
				{index + ":7", "inside the repository"},
				{index + ":11", "docs/guide/lost.md does not exist"},
			}},
		{"broken anchors", map[string]string{index: guideFixturePage(0, "# Top\n[a](#bottom)\n[b](one.md#Top)\n[One](one.md)"), one: guideFixturePage(1, "# Top\n")},
			[][2]string{{index + ":6", "no heading with anchor #bottom"}, {index + ":7", "no heading with anchor #Top"}}},
		{"missing slash command", map[string]string{index: guideFixturePage(0, "Type /ralph:gone or\n`/ralph:<name>`.\n\n```\n/ralph:lost\n```\n")},
			[][2]string{{index + ":9", "no slash command /ralph:lost"}, {index + ":5", "no slash command /ralph:gone"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g, problems := loadGuide(t, writeGuideFixture(t, tc.files))
			wantGuideProblems(t, slices.Concat(problems, g.checkStructure(), g.checkLinks(t), g.checkSlashCommands()), tc.want)
		})
	}
}

func TestGuidePlaceholderChecks(t *testing.T) {
	t.Parallel()
	const index = "docs/guide/README.md"
	page := func(flag, body string) string {
		return "---\ntitle: a\norder: 0\nplaceholder: " + flag + "\n---\n" + body
	}
	cases := []struct {
		name string
		page string
		want [][2]string
	}{
		{"no commands", page("true", "ralph will do this; `ralph` is planned, see `.ralph/config.yaml`.\n"), nil},
		{"written page", page("false", "`ralph status`\n"), nil},
		{"inline command", page("true", "Run\n`ralph status`.\n"), [][2]string{{index + ":7", `"ralph status"`}}},
		{"fenced command", page("true", "```sh\n$ ralph loop --task <ID>\n```\n"), [][2]string{{index + ":7", `"ralph loop --task <ID>"`}}},
		{"slash command", page("true", "Use /ralph:status.\n"), [][2]string{{index + ":6", `"/ralph:status"`}}},
		{"not a boolean", page("soon", ""), [][2]string{{index + ":1", "not true or false"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g, problems := loadGuide(t, writeGuideFixture(t, map[string]string{index: tc.page}))
			wantGuideProblems(t, slices.Concat(problems, g.checkPlaceholders()), tc.want)
		})
	}
}

func TestGuideCommandChecks(t *testing.T) {
	t.Parallel()
	skipCommandCheck(t)
	help := newCLIHelp(t)
	const index = "docs/guide/README.md"
	cases := []struct {
		name string
		body string
		want [][2]string
	}{
		{"valid forms", strings.Join([]string{
			"`ralph` `ralph --help` `ralph help task list` `ralph <command>` `ralph task ...` `/usr/share/ralph`",
			"`$ ralph task show <ID>` `ralph milestone create <initiative id> <title>`",
			"`ralph status --json | jq . && ralph version; ralph process status`",
			"`ralph loop (--milestone <ID> | --initiative <ID>) [--dry-run]` `ralph plan import [--take theirs|ours ID]...`",
			"`ralph task list --status=TODO,DONE -w --interval 2s --project-dir .`",
			"`ralph --project-dir bogus task list` `ralph process [flags]`",
			"Wrapped: `ralph loop",
			"--milestone M-1`.",
			"",
			"| `ralph doc list \\| head` |",
			"",
			"```sh",
			"# ralph bogus",
			"RALPH_LOG=debug ralph search \"--not-a-flag | ralph bogus\" > out.txt 2>&1",
			"echo \"$HOME\" && (ralph sync)",
			"ralph loop \\",
			"  --milestone M-1",
			"```",
		}, "\n"), nil},
		{"unknown command", "`ralph bogus`\n", [][2]string{{index + ":5", "\"bogus\" is not a command of `ralph`"}}},
		{"unknown subcommand", "text\n```\n$ ralph task bogus <ID>\n```\n", [][2]string{{index + ":7", "\"bogus\" is not a command of `ralph task`"}}},
		{"unknown command after a pipe", "`echo x | ralph nope`\n", [][2]string{{index + ":5", `"nope"`}}},
		{"unknown command after &&", "`ralph version && ralph nope`\n", [][2]string{{index + ":5", `"nope"`}}},
		{"unknown command in substitution", "`x=$(ralph nope)`\n", [][2]string{{index + ":5", `"nope"`}}},
		{"unknown flag", "```\nralph status \\\n  --bogus\n```\n", [][2]string{{index + ":6", "`ralph status` has no flag --bogus"}}},
		{"flag of another command", "`ralph status --milestone M-1`\n", [][2]string{{index + ":5", "no flag --milestone"}}},
		{"unknown flag in a usage group", "`ralph pr create (--milestone <ID> | --bogus <ID>)`\n", [][2]string{{index + ":5", "no flag --bogus"}}},
		{"unknown shorthand", "`ralph task list -z`\n", [][2]string{{index + ":5", "no flag -z"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g, problems := loadGuide(t, writeGuideFixture(t, map[string]string{index: guideFixturePage(0, tc.body)}))
			wantGuideProblems(t, slices.Concat(problems, g.checkCommands(t, help)), tc.want)
		})
	}
}
