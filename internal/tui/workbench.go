package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"acpprod/internal/genui"
	"acpprod/internal/mcpapps"
)

type workbench struct {
	runner   Runner
	opts     Options
	caps     genui.Caps
	reg      *genui.Registry
	plan     *genui.Plan
	title    string
	snaps    map[string]map[string]any
	selected map[string]string
	pages    map[string]int
	active   string
	readOnly bool
}

func isCharDevice(r any) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func newWorkbench(r Runner, in io.Reader, opts Options) *workbench {
	isTTY := isCharDevice(in)
	if opts.ForceInteractive {
		isTTY = true
	}
	caps := DetectCaps(opts, isTTY)
	wb := &workbench{
		runner:   r,
		opts:     opts,
		caps:     caps,
		reg:      genui.NewRegistry(),
		snaps:    map[string]map[string]any{},
		selected: map[string]string{},
		pages:    map[string]int{},
	}
	return wb
}

func (w *workbench) call(ctx context.Context, args ...string) ([]byte, error) {
	var out, errb bytes.Buffer
	code, err := w.runner.Run(ctx, args, strings.NewReader(""), &out, &errb)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("%s: exit %d: %s", strings.Join(args, " "), code, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

func (w *workbench) loadPlan(ctx context.Context) error {
	if w.opts.Workbench != "" {
		raw, err := w.call(ctx, "genui", "workbench", "--workbench", w.opts.Workbench, "--output", "json")
		if err != nil {
			return err
		}
		var env struct {
			Revision int64       `json:"revision"`
			Plan     *genui.Plan `json:"plan"`
		}
		if err := json.Unmarshal(raw, &env); err != nil || env.Plan == nil {
			return fmt.Errorf("workbench %s: no compiled plan in response", w.opts.Workbench)
		}
		w.plan = env.Plan
		w.title = w.opts.Workbench
	} else {
		id := w.opts.Template
		if id == "" {
			id = "sessions-approvals"
		}
		raw, err := w.call(ctx, "genui", "templates", "--output", "json")
		if err != nil {
			return err
		}
		var env struct {
			Templates []genui.Template `json:"templates"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			return fmt.Errorf("decode templates: %w", err)
		}
		var chosen *genui.Template
		for i := range env.Templates {
			if env.Templates[i].ID == id {
				chosen = &env.Templates[i]
			}
		}
		if chosen == nil {
			return fmt.Errorf("template %q not found", id)
		}
		defRaw, _ := json.Marshal(chosen.Definition)
		plan, ferrs := genui.Compile(defRaw, w.reg, w.reg.Limits)
		if len(ferrs) > 0 {
			return fmt.Errorf("template %s rejected: %s %s", id, ferrs[0].Pointer, ferrs[0].Message)
		}
		w.plan = plan
		w.title = chosen.Title
	}
	if w.active == "" {
		w.active = w.plan.Home
	}
	if w.opts.Page != "" {
		if _, ok := w.plan.Pages[w.opts.Page]; ok {
			w.active = w.opts.Page
		}
	}
	return nil
}

func (w *workbench) refresh(ctx context.Context) {
	for _, binding := range genui.SortedKeys(w.plan.Queries) {
		registered := w.plan.Queries[binding]
		if registered == "turns.recent" {
			continue
		}
		w.queryBinding(ctx, binding, registered, nil)
	}
	w.fetchSelectedTurns(ctx)
	w.validateSelection()
}

func (w *workbench) queryBinding(ctx context.Context, binding, registered string, args map[string]any) {
	argJSON := "{}"
	if len(args) > 0 {
		raw, _ := json.Marshal(args)
		argJSON = string(raw)
	}
	raw, err := w.call(ctx, "genui", "query", "--query", registered, "--args", argJSON, "--output", "json")
	if err != nil {
		w.snaps[binding] = map[string]any{"error": err.Error()}
		return
	}
	var snap map[string]any
	if err := json.Unmarshal(raw, &snap); err != nil {
		w.snaps[binding] = map[string]any{"error": "invalid snapshot JSON"}
		return
	}
	w.snaps[binding] = snap
}

// fetchSelectedTurns binds turns.recent to the currently selected session.
func (w *workbench) fetchSelectedTurns(ctx context.Context) {
	binding := ""
	for b, q := range w.plan.Queries {
		if q == "turns.recent" {
			binding = b
		}
	}
	if binding == "" {
		return
	}
	sid := w.selected["sessions"]
	if sid == "" {
		sid = w.selected[w.plan.Home]
	}
	if sid == "" {
		return
	}
	w.queryBinding(ctx, binding, "turns.recent", map[string]any{"session_id": sid, "limit": 5})
}

func (w *workbench) rows(binding string) []map[string]any {
	snap := w.snaps[binding]
	if snap == nil {
		return nil
	}
	structured, _ := snap["structured"].(map[string]any)
	if structured == nil {
		return nil
	}
	switch items := structured["items"].(type) {
	case []map[string]any:
		return items
	case []any:
		out := make([]map[string]any, 0, len(items))
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

func (w *workbench) metricValue(binding string) (string, bool) {
	snap := w.snaps[binding]
	if snap == nil {
		return "", false
	}
	structured, _ := snap["structured"].(map[string]any)
	if structured == nil {
		return "", false
	}
	v, ok := structured["value"]
	if !ok {
		return "", false
	}
	return fmt.Sprint(v), true
}

func (w *workbench) snapError(binding string) string {
	if snap := w.snaps[binding]; snap != nil {
		if e, ok := snap["error"].(string); ok {
			return e
		}
	}
	return ""
}

// selectableNode returns the first List/Table node of a page in tree order.
func (w *workbench) selectableNode(page string) (string, genui.Node, bool) {
	var foundName string
	var found genui.Node
	var walk func(name string) bool
	walk = func(name string) bool {
		n, ok := w.plan.Nodes[name]
		if !ok {
			return false
		}
		if n.Kind == "List" || n.Kind == "Table" {
			foundName, found = name, n
			return true
		}
		for _, ch := range n.Children {
			if walk(ch) {
				return true
			}
		}
		return false
	}
	walk(w.plan.Pages[page].Root)
	if foundName == "" {
		return "", genui.Node{}, false
	}
	return foundName, found, true
}

func (w *workbench) validateSelection() {
	for page := range w.plan.Pages {
		sel := w.selected[page]
		if sel == "" {
			continue
		}
		_, node, ok := w.selectableNode(page)
		if !ok {
			delete(w.selected, page)
			continue
		}
		found := false
		for _, row := range w.rows(node.Query) {
			if fmt.Sprint(row["id"]) == sel {
				found = true
				break
			}
		}
		if !found {
			delete(w.selected, page)
		}
	}
}

func (w *workbench) ensureSelection(page string) {
	if w.selected[page] != "" {
		return
	}
	_, node, ok := w.selectableNode(page)
	if !ok {
		return
	}
	rows := w.rows(node.Query)
	if len(rows) > 0 {
		w.selected[page] = fmt.Sprint(rows[0]["id"])
	}
}

// pageSize is the number of rows per page for lists/tables (read-only paging).
func (w *workbench) pageSize() int {
	if w.caps.Height > 0 && w.caps.Height < 18 {
		return 3
	}
	return 5
}

// pageRows returns the visible slice for a binding and the current page index
// plus total pages. Paging is purely local (no query, no write).
func (w *workbench) pageRows(binding string, rows []map[string]any) ([]map[string]any, int, int) {
	size := w.pageSize()
	total := (len(rows) + size - 1) / size
	if total < 1 {
		total = 1
	}
	cur := w.pages[w.active+"/"+binding]
	if cur >= total {
		cur = total - 1
	}
	if cur < 0 {
		cur = 0
	}
	start := cur * size
	end := start + size
	if start > len(rows) {
		start = len(rows)
	}
	if end > len(rows) {
		end = len(rows)
	}
	return rows[start:end], cur, total
}

func (w *workbench) turnPage(delta int) {
	_, node, ok := w.selectableNode(w.active)
	if !ok {
		return
	}
	rows := w.rows(node.Query)
	size := w.pageSize()
	total := (len(rows) + size - 1) / size
	if total <= 1 {
		return
	}
	key := w.active + "/" + node.Query
	cur := w.pages[key] + delta
	if cur < 0 {
		cur = 0
	}
	if cur >= total {
		cur = total - 1
	}
	w.pages[key] = cur
	// Keep the selection inside the visible page (stable row id).
	visible, _, _ := w.pageRows(node.Query, rows)
	if len(visible) > 0 {
		sel := w.selected[w.active]
		found := false
		for _, row := range visible {
			if fmt.Sprint(row["id"]) == sel {
				found = true
				break
			}
		}
		if !found {
			w.selected[w.active] = fmt.Sprint(visible[0]["id"])
		}
	}
}

func (w *workbench) moveSelection(page string, delta int) {
	_, node, ok := w.selectableNode(page)
	if !ok {
		return
	}
	rows := w.rows(node.Query)
	if len(rows) == 0 {
		delete(w.selected, page)
		return
	}
	cur := w.selected[page]
	idx := -1
	for i, row := range rows {
		if fmt.Sprint(row["id"]) == cur {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = 0
	} else {
		idx += delta
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(rows) {
		idx = len(rows) - 1
	}
	w.selected[page] = fmt.Sprint(rows[idx]["id"])
}

func (w *workbench) styleTitle(s string) string {
	if w.caps.Color && w.plan.Theme != "mono" {
		return "\x1b[1m" + s + "\x1b[0m"
	}
	return s
}

func (w *workbench) marker(selected bool) string {
	if !selected {
		return "  "
	}
	if w.caps.Unicode {
		return "❯ "
	}
	return "> "
}

// frame renders the whole workbench as plain lines (no clear-screen sequence).
func (w *workbench) frame() string {
	width := w.caps.Width
	if width <= 0 {
		width = 80
	}
	var lines []string
	lines = append(lines, w.styleTitle(w.title+" · "+w.plan.Theme))
	var nav []string
	for i, page := range w.plan.Navigation.Items {
		label := fmt.Sprintf("[%d] %s", i+1, page)
		if page == w.active {
			if w.caps.Unicode {
				label = "▸ " + label
			} else {
				label = "* " + label
			}
		}
		nav = append(nav, label)
	}
	placement := "nav(" + w.plan.Navigation.Placement + "): "
	lines = append(lines, wrapText(placement+strings.Join(nav, "  "), width)...)
	if w.plan.Theme != "compact" {
		lines = append(lines, strings.Repeat("-", minInt(width, 72)))
	}
	body := w.renderPage(w.active, 0)
	lines = append(lines, body...)
	if w.plan.Theme != "compact" {
		lines = append(lines, strings.Repeat("-", minInt(width, 72)))
	}
	lines = append(lines, w.footer(width)...)
	return strings.Join(lines, "\n") + "\n"
}

func (w *workbench) renderPage(page string, indent int) []string {
	root, ok := w.plan.Pages[page]
	if !ok {
		return []string{"(页面不存在)"}
	}
	var lines []string
	w.renderNode(root.Root, indent, &lines)
	return lines
}

func pad(s string, indent int) string {
	if indent <= 0 {
		return s
	}
	return strings.Repeat(" ", indent) + s
}

func (w *workbench) renderNode(name string, indent int, lines *[]string) {
	node, ok := w.plan.Nodes[name]
	if !ok {
		*lines = append(*lines, pad("(未知节点)", indent))
		return
	}
	switch node.Kind {
	case "Section":
		*lines = append(*lines, pad(w.styleTitle(Sanitize(node.Title)), indent))
		for _, ch := range node.Children {
			w.renderNode(ch, indent, lines)
		}
	case "Grid":
		w.renderGrid(node, indent, lines)
	case "Metric":
		if err := w.snapError(node.Query); err != "" {
			*lines = append(*lines, pad(Sanitize(node.Label)+": (数据不可用)", indent))
			return
		}
		v, ok := w.metricValue(node.Query)
		if !ok {
			v = "-"
		}
		unit := node.Unit
		if unit == "" {
			if spec, ok := w.reg.Query(w.plan.Queries[node.Query]); ok {
				unit = spec.Unit
			}
		}
		text := Sanitize(node.Label) + ": " + Sanitize(v)
		if unit != "" {
			text += " " + Sanitize(unit)
		}
		*lines = append(*lines, pad(text, indent))
	case "Table":
		w.renderTable(node, indent, lines)
	case "List":
		w.renderList(node, indent, lines)
	case "KeyValue":
		w.renderKeyValue(node, indent, lines)
	case "Chart":
		w.renderChart(node, indent, lines)
	case "Text":
		for _, ln := range wrapText(Sanitize(node.Text), w.caps.Width-indent) {
			*lines = append(*lines, pad(ln, indent))
		}
	case "Button":
		w.renderButton(node, indent, lines)
	case "OpenUI":
		w.renderOpenUI(node, indent, lines)
	default:
		*lines = append(*lines, pad("(不支持的组件: "+Sanitize(node.Kind)+")", indent))
	}
}

func (w *workbench) renderGrid(node genui.Node, indent int, lines *[]string) {
	cols := 1
	if len(node.Columns) > 0 {
		var parsed struct {
			Wide   int `json:"wide"`
			Narrow int `json:"narrow"`
		}
		if json.Unmarshal(node.Columns, &parsed) == nil {
			if w.caps.Width >= 80 && parsed.Wide > 1 {
				cols = parsed.Wide
			} else if parsed.Narrow > 1 {
				cols = parsed.Narrow
			}
		}
	}
	if cols <= 1 || len(node.Children) <= 1 {
		for _, ch := range node.Children {
			w.renderNode(ch, indent, lines)
		}
		return
	}
	colLines := make([][]string, len(node.Children))
	for i, ch := range node.Children {
		w.renderNode(ch, 0, &colLines[i])
	}
	colW := (w.caps.Width - indent) / cols
	if colW < 8 {
		colW = 8
	}
	maxRows := 0
	for _, cl := range colLines {
		if len(cl) > maxRows {
			maxRows = len(cl)
		}
	}
	for r := 0; r < maxRows; r++ {
		var row strings.Builder
		row.WriteString(strings.Repeat(" ", indent))
		for c := range colLines {
			cell := ""
			if r < len(colLines[c]) {
				cell = colLines[c][r]
			}
			if c < len(colLines)-1 {
				row.WriteString(padToWidth(truncateToWidth(cell, colW-1), colW))
			} else {
				row.WriteString(cell)
			}
		}
		*lines = append(*lines, strings.TrimRight(row.String(), " "))
	}
}

func (w *workbench) renderTable(node genui.Node, indent int, lines *[]string) {
	if title := node.Title; title != "" {
		*lines = append(*lines, pad(w.styleTitle(Sanitize(title)), indent))
	}
	if err := w.snapError(node.Query); err != "" {
		*lines = append(*lines, pad("(数据不可用)", indent))
		return
	}
	allRows := w.rows(node.Query)
	if len(allRows) == 0 {
		*lines = append(*lines, pad("(无条目)", indent))
		return
	}
	rows, curPage, totalPages := w.pageRows(node.Query, allRows)
	type col struct{ Key, Label, Unit string }
	var cols []col
	if len(node.Columns) > 0 {
		_ = json.Unmarshal(node.Columns, &cols)
	}
	if len(cols) == 0 {
		for _, k := range genui.SortedKeys(rows[0]) {
			cols = append(cols, col{Key: k, Label: k})
		}
	}
	narrow := w.caps.Width < 60
	sel := w.selected[w.active]
	if narrow {
		for _, row := range rows {
			id := fmt.Sprint(row["id"])
			*lines = append(*lines, pad(w.marker(id == sel)+Sanitize(id), indent))
			for _, c := range cols {
				v := Sanitize(fmt.Sprint(row[c.Key]))
				if c.Unit != "" {
					v += " " + Sanitize(c.Unit)
				}
				*lines = append(*lines, pad("  "+Sanitize(c.Label)+": "+v, indent))
			}
		}
		return
	}
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = DisplayWidth(Sanitize(c.Label))
	}
	for _, row := range rows {
		for i, c := range cols {
			if dw := DisplayWidth(Sanitize(fmt.Sprint(row[c.Key]))); dw > widths[i] {
				widths[i] = dw
			}
		}
	}
	var header strings.Builder
	header.WriteString("  ")
	for i, c := range cols {
		header.WriteString(padToWidth(Sanitize(c.Label), widths[i]+2))
	}
	*lines = append(*lines, pad(strings.TrimRight(header.String(), " "), indent))
	for _, row := range rows {
		id := fmt.Sprint(row["id"])
		var b strings.Builder
		b.WriteString(w.marker(id == sel))
		for i, c := range cols {
			cell := Sanitize(fmt.Sprint(row[c.Key]))
			if c.Unit != "" {
				cell += " " + Sanitize(c.Unit)
			}
			b.WriteString(padToWidth(truncateToWidth(cell, widths[i]), widths[i]+2))
		}
		*lines = append(*lines, pad(strings.TrimRight(b.String(), " "), indent))
	}
	if totalPages > 1 {
		*lines = append(*lines, pad(fmt.Sprintf("第 %d/%d 页（n 下一页 · p 上一页）", curPage+1, totalPages), indent))
	}
}

func (w *workbench) renderList(node genui.Node, indent int, lines *[]string) {
	if title := node.Title; title != "" {
		*lines = append(*lines, pad(w.styleTitle(Sanitize(title)), indent))
	}
	if err := w.snapError(node.Query); err != "" {
		*lines = append(*lines, pad("(数据不可用)", indent))
		return
	}
	allRows := w.rows(node.Query)
	if len(allRows) == 0 {
		*lines = append(*lines, pad("(无条目)", indent))
		return
	}
	rows, curPage, totalPages := w.pageRows(node.Query, allRows)
	sel := w.selected[w.active]
	for _, row := range rows {
		id := fmt.Sprint(row["id"])
		text := Sanitize(fmt.Sprint(row[node.Primary]))
		if node.Secondary != "" {
			text += "  " + Sanitize(fmt.Sprint(row[node.Secondary]))
		}
		for i, ln := range wrapText(text, w.caps.Width-indent-2) {
			prefix := w.marker(id == sel)
			if i > 0 {
				prefix = "  "
			}
			*lines = append(*lines, pad(prefix+ln, indent))
		}
	}
	if totalPages > 1 {
		*lines = append(*lines, pad(fmt.Sprintf("第 %d/%d 页（n 下一页 · p 上一页）", curPage+1, totalPages), indent))
	}
}

func (w *workbench) renderKeyValue(node genui.Node, indent int, lines *[]string) {
	if title := node.Title; title != "" {
		*lines = append(*lines, pad(w.styleTitle(Sanitize(title)), indent))
	}
	rows := w.rows(node.Query)
	if len(rows) == 0 {
		*lines = append(*lines, pad("(无条目)", indent))
		return
	}
	for _, row := range rows {
		for _, k := range genui.SortedKeys(row) {
			*lines = append(*lines, pad(Sanitize(k)+": "+Sanitize(fmt.Sprint(row[k])), indent))
		}
	}
}

func (w *workbench) renderChart(node genui.Node, indent int, lines *[]string) {
	if title := node.Title; title != "" {
		*lines = append(*lines, pad(w.styleTitle(Sanitize(title)), indent))
	}
	rows := w.rows(node.Query)
	if len(rows) == 0 {
		*lines = append(*lines, pad("(无数据)", indent))
		return
	}
	group := node.Group
	if group == "" {
		group = "session_id"
	}
	counts := map[string]int{}
	var order []string
	for _, row := range rows {
		key := fmt.Sprint(row[group])
		if _, seen := counts[key]; !seen {
			order = append(order, key)
		}
		counts[key]++
	}
	sort.Strings(order)
	unit := Sanitize(node.Unit)
	barChar := "#"
	if w.caps.Unicode {
		barChar = "█"
	}
	for _, key := range order {
		n := counts[key]
		label := Sanitize(key)
		bar := strings.Repeat(barChar, n)
		line := fmt.Sprintf("%s %s %d %s", label, bar, n, unit)
		*lines = append(*lines, pad(truncateToWidth(line, w.caps.Width-indent), indent))
	}
}

func (w *workbench) renderButton(node genui.Node, indent int, lines *[]string) {
	def, ok := w.plan.Actions[node.Action]
	if !ok {
		return
	}
	spec, ok := w.reg.Action(def.Kind)
	if !ok {
		return
	}
	label := Sanitize(node.Label)
	if spec.Local {
		target := ""
		if def.Kind == "navigate" {
			target = " → " + Sanitize(def.Page)
		}
		*lines = append(*lines, pad("["+label+"]"+target, indent))
		return
	}
	if !w.caps.Interactive {
		return
	}
	*lines = append(*lines, pad("["+label+"]（动作走可信 CLI，见页脚）", indent))
}

func (w *workbench) renderOpenUI(node genui.Node, indent int, lines *[]string) {
	calls, err := genui.ParseOpenUI(node.Content, w.reg.OpenUIKinds, w.plan.Queries)
	if err != nil {
		preview := Sanitize(node.Content)
		if len(preview) > 60 {
			preview = preview[:60]
		}
		*lines = append(*lines, pad("(OpenUI 内容无法解析，已安全退化: "+preview+")", indent))
		return
	}
	for _, ln := range genui.RenderOpenUIPlain(calls) {
		for _, wrapped := range wrapText(Sanitize(ln), w.caps.Width-indent) {
			*lines = append(*lines, pad(wrapped, indent))
		}
	}
}

func (w *workbench) footer(width int) []string {
	var out []string
	_, node, ok := w.selectableNode(w.active)
	if ok && w.caps.Interactive {
		if sel := w.selected[w.active]; sel != "" {
			rows := w.rows(node.Query)
			for _, row := range rows {
				if fmt.Sprint(row["id"]) != sel {
					continue
				}
				registered := w.plan.Queries[node.Query]
				if registered == "approvals.pending" {
					version := fmt.Sprint(row["version"])
					out = append(out, "可信动作（复制到 CLI 执行）:")
					out = append(out, fmt.Sprintf("  acp approvals decide --id %s --data '{\"decision\":\"approve\",\"expected_version\":%s}'", Sanitize(sel), version))
					out = append(out, fmt.Sprintf("  acp approvals decide --id %s --data '{\"decision\":\"deny\",\"expected_version\":%s}'", Sanitize(sel), version))
				}
				if registered == "escalations.open" {
					out = append(out, "可信动作（复制到 CLI 执行）:")
					out = append(out, fmt.Sprintf("  acp escalations reply --id %s --text '<回答>'", Sanitize(sel)))
				}
			}
		}
	}
	if w.caps.Interactive {
		out = append(out, "键位：1/2/3 切屏 · j/k 移动 · n/p 翻页 · r 刷新 · q 退出")
	} else {
		out = append(out, "(非交互输出：只读快照)")
	}
	var wrapped []string
	for _, ln := range out {
		wrapped = append(wrapped, wrapText(ln, width)...)
	}
	return wrapped
}

// Projection returns the shared semantic intent projection for the loaded
// definition and snapshot, filtered by this terminal's capabilities.
func (w *workbench) Projection() []genui.RegisteredIntent {
	scope := w.opts.ScopeKey
	if scope == "" {
		scope = "client"
	}
	return genui.ProjectIntents(scope, w.plan, w.snaps, w.caps, w.reg)
}

// runResult renders one MCP Apps result envelope at the highest level the
// terminal supports (L3 adapter, else L1 structured/text/unavailable).
func runResult(ctx context.Context, r Runner, out io.Writer, opts Options) error {
	raw, err := runCLI(ctx, r, "genui", "result", "get", "--id", opts.Result, "--output", "json")
	if err != nil {
		return err
	}
	var env struct {
		CallID        string         `json:"call_id"`
		ResultVersion int64          `json:"result_version"`
		Structured    map[string]any `json:"structured"`
		SafeText      string         `json:"safe_text"`
		AppRef        *genui.AppRef  `json:"app_ref"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("decode result: %w", err)
	}
	res := genui.Result{CallID: env.CallID, ResultVersion: env.ResultVersion, Structured: env.Structured, SafeText: env.SafeText, AppRef: env.AppRef}
	isTTY := opts.ForceInteractive || isCharDevice(os.Stdin)
	caps := DetectCaps(opts, isTTY)
	var reg *mcpapps.Registry
	var warnings []string
	if len(opts.Adapters) > 0 {
		reg, warnings = mcpapps.LoadAdapters(opts.Adapters)
	} else {
		reg, warnings = mcpapps.AdaptersFromEnv()
	}
	view := mcpapps.Resolve(res, reg, caps)
	width := caps.Width
	if width <= 0 {
		width = 80
	}
	lines := []string{fmt.Sprintf("MCP Apps 结果 %s v%d · %s/%s", Sanitize(view.CallID), view.ResultVersion, view.Level, view.Mode)}
	for _, wmsg := range warnings {
		lines = append(lines, "适配器配置警告: "+Sanitize(wmsg))
	}
	switch view.Mode {
	case "adapter":
		for _, c := range view.Components {
			switch c.Kind {
			case "text":
				for _, ln := range c.Lines {
					lines = append(lines, wrapText(Sanitize(ln), width)...)
				}
			case "metric":
				text := Sanitize(c.Label) + ": " + Sanitize(c.Value)
				if c.Unit != "" {
					text += " " + Sanitize(c.Unit)
				}
				lines = append(lines, wrapText(text, width)...)
			default:
				for _, it := range c.Items {
					lines = append(lines, wrapText(Sanitize(fmt.Sprint(it)), width)...)
				}
			}
		}
	case "structured":
		for _, ln := range mcpapps.StructuredLines(view.Structured) {
			lines = append(lines, wrapText(Sanitize(ln), width)...)
		}
	case "text":
		for _, ln := range strings.Split(Sanitize(view.Text), "\n") {
			lines = append(lines, wrapText(ln, width)...)
		}
	default:
		lines = append(lines, wrapText(Sanitize(view.Message), width)...)
	}
	if view.HandoffAvailable {
		sid := opts.ResultSession
		if sid == "" {
			sid = "<session>"
		}
		host := opts.TrustedBridge
		if host == "" {
			host = "webui"
		}
		lines = append(lines, "显式交接（不会自动打开浏览器，也不会重调工具或隐式审批）:")
		lines = append(lines, fmt.Sprintf("  acp genui handoff issue --data '{\"session_id\":\"%s\",\"call_id\":\"%s\",\"result_version\":%d,\"host\":\"%s\"}'",
			Sanitize(sid), Sanitize(view.CallID), view.ResultVersion, Sanitize(host)))
	}
	fmt.Fprintln(out, strings.Join(lines, "\n"))
	return nil
}

func runCLI(ctx context.Context, r Runner, args ...string) ([]byte, error) {
	var out, errb bytes.Buffer
	code, err := r.Run(ctx, args, strings.NewReader(""), &out, &errb)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("%s: exit %d: %s", strings.Join(args, " "), code, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// Run renders the definition-driven workbench. It returns nil when the user
// quits with q/ctrl-c.
func Run(ctx context.Context, r Runner, in io.Reader, out io.Writer, opts Options) error {
	if opts.Result != "" {
		return runResult(ctx, r, out, opts)
	}
	wb := newWorkbench(r, in, opts)
	if err := wb.loadPlan(ctx); err != nil {
		return err
	}
	wb.refresh(ctx)
	wb.ensureSelection(wb.active)
	if opts.PrintPlan {
		raw, _ := json.MarshalIndent(wb.plan, "", "  ")
		fmt.Fprintln(out, string(raw))
		return nil
	}
	if opts.Project {
		proj := wb.Projection()
		if proj == nil {
			proj = []genui.RegisteredIntent{}
		}
		raw, _ := json.MarshalIndent(proj, "", "  ")
		fmt.Fprintln(out, string(raw))
		return nil
	}
	paint := func() {
		if wb.caps.Interactive {
			fmt.Fprint(out, "\x1b[H\x1b[2J")
		}
		fmt.Fprint(out, wb.frame())
	}
	paint()
	if opts.Once || !wb.caps.Interactive {
		return nil
	}
	interval := opts.Interval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	if f, ok := in.(*os.File); ok && isCharDevice(in) {
		if st := enterCbreak(f); st != nil {
			defer restoreTerm(f, st)
		}
	}
	keys := make(chan byte, 8)
	go func() {
		buf := make([]byte, 1)
		for {
			if _, err := in.Read(buf); err != nil {
				close(keys)
				return
			}
			keys <- buf[0]
		}
	}()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			wb.refresh(ctx)
			paint()
		case k, ok := <-keys:
			if !ok {
				return nil
			}
			switch k {
			case 'q', 3:
				return nil
			case '1', '2', '3', '4', '5', '6', '7', '8', '9':
				idx := int(k - '1')
				if idx < len(wb.plan.Navigation.Items) {
					wb.active = wb.plan.Navigation.Items[idx]
					wb.ensureSelection(wb.active)
					paint()
				}
			case 'j':
				wb.moveSelection(wb.active, 1)
				paint()
			case 'k':
				wb.moveSelection(wb.active, -1)
				paint()
			case 'n':
				wb.turnPage(1)
				paint()
			case 'p':
				wb.turnPage(-1)
				paint()
			case 'r':
				wb.refresh(ctx)
				paint()
			}
		}
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
