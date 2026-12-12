package markdown

import (
	"strconv"
	"strings"

	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// ParseBlocks parses Markdown into block-level elements (matching testdata/markdown/cases.json).
func ParseBlocks(md string) []Block {
	return parseBlocksWork(md, nil)
}

func parseBlocksWork(md string, w *workTracker) []Block {
	if md == "" {
		return blocksOf([][]rune{nil}, 0, w)
	}
	runes := []rune(md)
	lineCount := 1
	for _, c := range runes {
		if c == '\n' || c == '\r' {
			lineCount++
		}
	}
	lines := make([][]rune, 0, lineCount)
	start := 0
	for i := 0; i < len(runes); i++ {
		w.step()
		c := runes[i]
		if c == '\n' || c == '\r' {
			lines = append(lines, runes[start:i:i])
			if c == '\r' && i+1 < len(runes) && runes[i+1] == '\n' {
				i++
				w.step()
			}
			start = i + 1
		}
	}
	lines = append(lines, runes[start:len(runes):len(runes)])
	return blocksOf(lines, 0, w)
}

func joinRunes(lines [][]rune, w *workTracker) string {
	var sb strings.Builder
	for i, l := range lines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		for _, r := range l {
			w.step()
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

type fence struct {
	mark  rune
	count int
	lang  string
}

func fenceOf(line []rune, w *workTracker) (fence, bool) {
	i := indentOf(line, w)
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return fence{}, false
	}
	mark := line[i]
	start := i
	for i < len(line) && line[i] == mark {
		w.step()
		i++
	}
	count := i - start
	if count < 3 {
		return fence{}, false
	}
	for i < len(line) && isSpace(line[i], w) {
		i++
	}
	word := i
	for i < len(line) && !isSpace(line[i], w) && line[i] != '`' {
		i++
	}
	return fence{
		mark:  mark,
		count: count,
		lang:  strings.ToLower(string(line[word:i])),
	}, true
}

func closesFence(line []rune, mark rune, n int, w *workTracker) bool {
	t := trimRunes(line, w)
	return len(t) >= n && allRune(t, mark, w)
}

func tableSep(line []rune, w *workTracker) bool {
	s := trimRunes(line, w)
	if len(s) > 0 && s[0] == '|' {
		s = s[1:]
	}
	if len(s) > 0 && s[len(s)-1] == '|' {
		s = s[:len(s)-1]
	}
	start := 0
	for i := 0; i <= len(s); i++ {
		w.step()
		if i < len(s) && s[i] != '|' {
			continue
		}
		cell := s[start:i]
		start = i + 1
		lo, hi := 0, len(cell)
		for lo < hi && isSpace(cell[lo], w) {
			lo++
		}
		for hi > lo && isSpace(cell[hi-1], w) {
			hi--
		}
		if lo < hi && cell[lo] == ':' {
			lo++
		}
		if hi > lo && cell[hi-1] == ':' {
			hi--
		}
		if hi <= lo || !allRune(cell[lo:hi], '-', w) {
			return false
		}
	}
	return true
}

func headingOf(line []rune, w *workTracker) (Block, bool) {
	i := 0
	for i < 3 && i < len(line) && isSpace(line[i], w) {
		i++
	}
	hashes := i
	for i < len(line) && line[i] == '#' {
		w.step()
		i++
	}
	level := i - hashes
	if level < 1 || level > 6 || i >= len(line) || !isSpace(line[i], w) {
		return Block{}, false
	}
	end := len(line)
	for end > i && isSpace(line[end-1], w) {
		end--
	}
	for end > i && line[end-1] == '#' {
		w.step()
		end--
	}
	for end > i && isSpace(line[end-1], w) {
		end--
	}
	for i < end && isSpace(line[i], w) {
		i++
	}
	text := line[i:end]
	for _, r := range text {
		w.step()
		if isLineEnd(r) {
			return Block{}, false
		}
	}
	return Block{Kind: BlockHeading, Level: level, Text: string(text)}, true
}

func isRule(line []rune, w *workTracker) bool {
	at := indentOf(line, w)
	if at > 3 || at >= len(line) {
		return false
	}
	mark := line[at]
	if mark != '-' && mark != '*' && mark != '_' {
		return false
	}
	n := 0
	for _, c := range line[at:] {
		if c == mark {
			w.step()
			n++
		} else if !isSpace(c, w) {
			return false
		}
	}
	return n >= 3
}

func quoteOf(line []rune, w *workTracker) ([]rune, bool) {
	i := 0
	for i < 3 && i < len(line) && isSpace(line[i], w) {
		i++
	}
	if i >= len(line) || line[i] != '>' {
		return nil, false
	}
	i++
	if i < len(line) && isSpace(line[i], w) {
		i++
	}
	rest := line[i:]
	for _, r := range rest {
		w.step()
		if isLineEnd(r) {
			return nil, false
		}
	}
	return rest, true
}

func listLineOf(line []rune, w *workTracker) (marker, text []rune, ok bool) {
	i := indentOf(line, w)
	start := i
	if i >= len(line) {
		return nil, nil, false
	}
	if line[i] == '-' || line[i] == '*' || line[i] == '+' {
		i++
	} else {
		for i < len(line) && i-start < 9 && isAsciiDigit(line[i]) {
			w.step()
			i++
		}
		if i <= start || i >= len(line) || (line[i] != '.' && line[i] != ')') {
			return nil, nil, false
		}
		i++
	}
	marker = line[start:i]
	if i >= len(line) || !isSpace(line[i], w) {
		return nil, nil, false
	}
	for i < len(line) && isSpace(line[i], w) {
		i++
	}
	text = line[i:]
	for _, r := range text {
		w.step()
		if isLineEnd(r) {
			return nil, nil, false
		}
	}
	return marker, text, true
}

func isList(line []rune, w *workTracker) bool {
	_, _, ok := listLineOf(line, w)
	return ok
}

func isOrdered(line []rune, w *workTracker) bool {
	marker, _, ok := listLineOf(line, w)
	return ok && len(marker) > 0 && isAsciiDigit(marker[0])
}

// TableCells splits a table row into cells at unescaped pipes outside inline code and formulas.
func TableCells(line string) []string {
	return cellsOf([]rune(line), nil)
}

func cellsOf(line []rune, w *workTracker) []string {
	s := trimRunes(line, w)
	if len(s) > 0 && s[0] == '|' {
		s = s[1:]
	}
	end := len(s)
	if end > 0 && s[end-1] == '|' && !escapedAt(s, end-1, w) {
		end--
	}
	row := s[:end]
	rawRanges := mathRanges(row, false, w)
	formulas := make(map[int]mathRange, len(rawRanges))
	for _, r := range rawRanges {
		formulas[r.start] = r
	}
	masked := maskMath(row, rawRanges, w)

	ticks := make(map[int]int)
	for i := 0; i < len(masked); {
		w.step()
		if masked[i] != '`' {
			i++
			continue
		}
		j := i + 1
		for j < len(masked) && masked[j] == '`' {
			w.step()
			j++
		}
		ticks[j-i]++
		i = j
	}

	var out []string
	var cell []rune
	push := func() {
		out = append(out, string(trimRunes(cell, w)))
		cell = cell[:0]
	}
	code := 0
	for i := 0; i < len(row); {
		w.step()
		if formula, ok := formulas[i]; ok {
			cell = append(cell, row[i:formula.end]...)
			i = formula.end
			continue
		}
		c := row[i]
		if c == '\\' && i+1 < len(row) && (row[i+1] == '|' || row[i+1] == '\\') {
			if row[i+1] == '|' {
				cell = append(cell, '|')
			} else {
				cell = append(cell, '\\', '\\')
			}
			i += 2
		} else if c == '`' {
			j := i + 1
			for j < len(row) && row[j] == '`' {
				w.step()
				j++
			}
			n := j - i
			left := ticks[n] - 1
			ticks[n] = left
			if code == 0 && !escapedAt(row, i, w) && left > 0 {
				code = n
			} else if code == n {
				code = 0
			}
			cell = append(cell, row[i:j]...)
			i = j
		} else if c == '|' && code == 0 {
			push()
			i++
		} else if c == '<' && code == 0 {
			if next, ok := brEnd(row, i); ok {
				cell = append(cell, '\n')
				i = next
			} else {
				cell = append(cell, c)
				i++
			}
		} else {
			cell = append(cell, c)
			i++
		}
	}
	push()
	return out
}

func brEnd(row []rune, i int) (int, bool) {
	if i+3 >= len(row) || (row[i+1] != 'b' && row[i+1] != 'B') || (row[i+2] != 'r' && row[i+2] != 'R') {
		return 0, false
	}
	j := i + 3
	for j < len(row) && (row[j] == ' ' || row[j] == '\t') {
		j++
	}
	if j < len(row) && row[j] == '/' {
		j++
	}
	if j < len(row) && row[j] == '>' {
		return j + 1, true
	}
	return 0, false
}

func containsPipe(line []rune, w *workTracker) bool {
	for _, r := range line {
		w.step()
		if r == '|' {
			return true
		}
	}
	return false
}

func blocksOf(lines [][]rune, depth int, w *workTracker) []Block {
	if depth >= MaxDepth {
		return []Block{{Kind: BlockParagraph, Text: joinRunes(lines, w)}}
	}
	nextNonBlank := make([]int, len(lines))
	nextLine := len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		nextNonBlank[i] = nextLine
		if !isBlankLine(lines[i], w) {
			nextLine = i
		}
	}
	formulas := mathParagraphs(lines, w)
	var out []Block
	var text [][]rune
	flush := func() {
		if len(text) > 0 {
			out = append(out, Block{Kind: BlockParagraph, Text: joinRunes(text, w)})
			text = text[:0]
		}
	}
	for i := 0; i < len(lines); {
		w.step()
		line := lines[i]
		if isBlankLine(line, w) {
			flush()
			i++
			continue
		}
		if f, ok := fenceOf(line, w); ok {
			var body [][]rune
			indent := indentOf(line, w)
			j := i + 1
			for j < len(lines) && !closesFence(lines[j], f.mark, f.count, w) {
				cut := indentOf(lines[j], w)
				if indent < cut {
					cut = indent
				}
				body = append(body, lines[j][cut:])
				j++
			}
			flush()
			out = append(out, Block{Kind: BlockCode, Lang: f.lang, Text: joinRunes(body, w)})
			i = j + 1
			continue
		}
		if formulaEnd, ok := formulas[i]; ok {
			flush()
			out = append(out, Block{Kind: BlockParagraph, Text: joinRunes(lines[i:formulaEnd+1], w)})
			i = formulaEnd + 1
			continue
		}
		if containsPipe(line, w) && i+1 < len(lines) && tableSep(lines[i+1], w) {
			head := cellsOf(line, w)
			sep := cellsOf(lines[i+1], w)
			if len(head) <= len(sep) {
				j := i + 2
				for j < len(lines) && containsPipe(lines[j], w) && !isBlankLine(lines[j], w) {
					j++
				}
				cols := len(head)
				numRows := j - (i + 2)
				if cols == 0 || cols > maxTableCols || numRows > maxTableCells/cols {
					text = append(text, lines[i:j]...)
					i = j
					continue
				}
				align := make([]TableAlign, cols)
				for k := 0; k < cols; k++ {
					w.step()
					c := sep[k]
					hasLeft := strings.HasPrefix(c, ":")
					hasRight := strings.HasSuffix(c, ":")
					switch {
					case hasLeft && hasRight:
						align[k] = AlignCenter
					case hasRight:
						align[k] = AlignRight
					case hasLeft:
						align[k] = AlignLeft
					default:
						align[k] = AlignNone
					}
				}
				rows := make([][]string, 0, numRows)
				for rLine := i + 2; rLine < j; rLine++ {
					rows = append(rows, cellsOf(lines[rLine], w))
				}
				flush()
				out = append(out, Block{Kind: BlockTable, Head: head, Align: align, Rows: rows})
				i = j
				continue
			}
		}
		if h, ok := headingOf(line, w); ok {
			flush()
			out = append(out, h)
			i++
			continue
		}
		if isRule(line, w) {
			flush()
			out = append(out, Block{Kind: BlockRule})
			i++
			continue
		}
		if _, ok := quoteOf(line, w); ok {
			flush()
			var body [][]rune
			j := i
			for j < len(lines) {
				q, qok := quoteOf(lines[j], w)
				if !qok {
					break
				}
				body = append(body, q)
				j++
			}
			out = append(out, Block{Kind: BlockQuote, Blocks: blocksOf(body, depth+1, w)})
			i = j
			continue
		}
		if isList(line, w) {
			flush()
			base := indentOf(line, w)
			kind := isOrdered(line, w)
			var body [][]rune
			j := i
			for j < len(lines) {
				l := lines[j]
				if isBlankLine(l, w) {
					if nextNonBlank[j] >= len(lines) {
						break
					}
					next := lines[nextNonBlank[j]]
					if indentOf(next, w) <= base && !isList(next, w) {
						break
					}
					body = append(body, l)
					j++
					continue
				}
				lazy := len(body) > 0 && !isBlankLine(body[len(body)-1], w)
				indent := indentOf(l, w)
				if indent < base || (indent == base && !isList(l, w) && len(body) > 0 && !lazy) {
					break
				}
				if j > i && indent <= base+1 && isList(l, w) && isOrdered(l, w) != kind {
					break
				}
				body = append(body, l)
				j++
			}
			out = append(out, parseList(body, base, depth, w))
			i = j
			continue
		}
		text = append(text, line)
		i++
	}
	flush()
	return out
}

func taskOf(text []rune, w *workTracker) (TaskState, []rune, bool) {
	if len(text) < 4 || text[0] != '[' || text[2] != ']' || !isSpace(text[3], w) {
		return TaskNone, nil, false
	}
	var task TaskState
	switch text[1] {
	case ' ':
		task = TaskTodo
	case 'x', 'X':
		task = TaskDone
	default:
		return TaskNone, nil, false
	}
	i := 3
	for i < len(text) && isSpace(text[i], w) {
		i++
	}
	return task, text[i:], true
}

func parseList(lines [][]rune, base, depth int, w *workTracker) Block {
	type rawItem struct {
		text [][]rune
		rest [][]rune
	}
	firstMarker, _, _ := listLineOf(lines[0], w)
	ordered := len(firstMarker) > 0 && isAsciiDigit(firstMarker[0])
	var rawItems []rawItem
	for _, l := range lines {
		marker, itemText, isMarker := listLineOf(l, w)
		_ = marker
		if isMarker && indentOf(l, w) <= base+1 {
			rawItems = append(rawItems, rawItem{text: [][]rune{itemText}})
			continue
		}
		cur := &rawItems[len(rawItems)-1]
		if len(cur.rest) == 0 && !isBlankLine(l, w) && !isMarker {
			if _, isFence := fenceOf(l, w); !isFence {
				cur.text = append(cur.text, trimRunes(l, w))
				continue
			}
		}
		cur.rest = append(cur.rest, l)
	}

	strip := func(rest [][]rune) [][]rune {
		shared := -1
		for _, r := range rest {
			if !isBlankLine(r, w) {
				ind := indentOf(r, w)
				if shared < 0 || ind < shared {
					shared = ind
				}
			}
		}
		if shared < 0 {
			shared = 0
		}
		stripped := make([][]rune, len(rest))
		for k, r := range rest {
			cut := indentOf(r, w)
			if shared < cut {
				cut = shared
			}
			stripped[k] = r[cut:]
		}
		return stripped
	}

	start := 1
	if ordered {
		dEnd := 0
		for dEnd < len(firstMarker) && isAsciiDigit(firstMarker[dEnd]) {
			dEnd++
		}
		if v, err := strconv.Atoi(string(firstMarker[:dEnd])); err == nil {
			start = v
		}
	}

	items := make([]ListItem, len(rawItems))
	for idx, raw := range rawItems {
		var joined []rune
		for k, l := range raw.text {
			if k > 0 {
				joined = append(joined, '\n')
			}
			joined = append(joined, l...)
		}
		hasNonBlankRest := false
		for _, r := range raw.rest {
			if !isBlankLine(r, w) {
				hasNonBlankRest = true
				break
			}
		}
		var children []Block
		if hasNonBlankRest {
			children = blocksOf(strip(raw.rest), depth+1, w)
		}
		if task, restText, ok := taskOf(joined, w); ok {
			items[idx] = ListItem{Text: string(restText), Task: task, Children: children}
		} else {
			items[idx] = ListItem{Text: string(joined), Task: TaskNone, Children: children}
		}
	}
	return Block{
		Kind:    BlockList,
		Ordered: ordered,
		Start:   start,
		Items:   items,
	}
}

var blankCells = map[string]bool{
	"": true, "-": true, "–": true, "—": true, "N/A": true, "n/a": true,
}

func isUnitLetter(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == 'µ'
}

func quantity(v []rune, w *workTracker) bool {
	n := len(v)
	i := 0
	for i < n && strings.ContainsRune("+-−~≈<>≤≥$¥€£", v[i]) {
		w.step()
		i++
	}
	for {
		w.step()
		if i >= n || !isAsciiDigit(v[i]) {
			return false
		}
		i++
		for i < n && (isAsciiDigit(v[i]) || v[i] == ',' || v[i] == '.' || v[i] == ':') {
			w.step()
			i++
		}
		j := i
		if i < n && isSpace(v[i], w) {
			j = i + 1
		}
		if j < n && (v[j] == '%' || v[j] == '‰' || v[j] == '°') {
			i = j + 1
		} else {
			k := j
			for k < n && isUnitLetter(v[k]) {
				w.step()
				k++
			}
			if k > j && k-j <= 5 {
				i = k
			}
		}
		if i == n {
			return true
		}
		if !isSpace(v[i], w) {
			return false
		}
		for i < n && isSpace(v[i], w) {
			i++
		}
		if i < n && (v[i] == '+' || v[i] == '-' || v[i] == '−' || v[i] == '/') {
			i++
			if i < n && isSpace(v[i], w) {
				i++
			}
		}
	}
}

// NumericColumn reports whether cells hold quantities and should right-align when unaligned.
func NumericColumn(cells []string) bool {
	return numericColumnWork(cells, nil)
}

func numericColumnWork(cells []string, w *workTracker) bool {
	n := 0
	for _, c := range cells {
		v := trimRunes([]rune(ShownText(parseSpans([]rune(c), w))), w)
		if blankCells[string(v)] {
			continue
		}
		if !quantity(v, w) {
			return false
		}
		n++
	}
	return n > 0
}

func shownSpanText(spans []Span, w *workTracker) string {
	var sb strings.Builder
	appendShownWork(spans, &sb, w)
	return sb.String()
}

func appendShownWork(spans []Span, out *strings.Builder, w *workTracker) {
	for _, s := range spans {
		w.step()
		switch s.Kind {
		case SpanText, SpanCode, SpanMath, SpanLink, SpanRef:
			w.add(len(s.Text))
			out.WriteString(s.Text)
		case SpanBold, SpanItalic, SpanStrike:
			appendShownWork(s.Children, out, w)
		}
	}
}

func tableFallbackText(b Block, w *workTracker) string {
	var sb strings.Builder
	writeRow := func(cells []string) {
		sb.WriteString("| ")
		for idx, c := range cells {
			w.step()
			w.add(len(c))
			if idx > 0 {
				sb.WriteString(" | ")
			}
			sb.WriteString(c)
		}
		sb.WriteString(" |")
	}
	writeRow(b.Head)
	sb.WriteString("\n|")
	for idx := range b.Head {
		w.step()
		var a TableAlign
		if idx < len(b.Align) {
			a = b.Align[idx]
		}
		switch a {
		case AlignLeft:
			sb.WriteString(" :--- |")
		case AlignCenter:
			sb.WriteString(" :---: |")
		case AlignRight:
			sb.WriteString(" ---: |")
		default:
			sb.WriteString(" --- |")
		}
	}
	for _, row := range b.Rows {
		w.step()
		sb.WriteByte('\n')
		writeRow(row)
	}
	return sb.String()
}

// LooseList reports whether any item in items has a line break or exceeds LooseOver display columns.
func LooseList(items []string) bool {
	for _, item := range items {
		if strings.ContainsRune(item, '\n') {
			return true
		}
		if shownWidth(InlineSpans(item)) > LooseOver {
			return true
		}
	}
	return false
}

func isWideRune(v rune) bool {
	return v >= 0x2E80 && !(v >= 0xFF61 && v <= 0xFFDC) && !(v >= 0xFFE8 && v <= 0xFFEE)
}

func shownWidth(spans []Span) int {
	width := 0
	for _, r := range ShownText(spans) {
		if isWideRune(r) {
			width += 2
		} else {
			width++
		}
	}
	return width
}

// BoldHeading reports whether text is a single standalone **bold** line (with optional trailing colon).
func BoldHeading(text string) bool {
	return boldHeadingWork(text, nil)
}

func boldHeadingWork(text string, w *workTracker) bool {
	t := trimRunes([]rune(text), w)
	if len(t) > 0 && (t[len(t)-1] == ':' || t[len(t)-1] == '：') {
		t = t[:len(t)-1]
	}
	if !startsWithAt(t, "**", 0) {
		return false
	}
	var dead []bool
	_, end, ok := doubled(t, 0, '*', &dead, w)
	return ok && end+2 == len(t)
}

// Parse parses Markdown and LaTeX math into a complete cross-platform MarkdownDocument protobuf.
func Parse(md string) *corev1.MarkdownDocument {
	return parseDocWork(md, nil)
}

func parseDocWork(md string, w *workTracker) *corev1.MarkdownDocument {
	if md == "" {
		return &corev1.MarkdownDocument{}
	}
	blocks := parseBlocksWork(md, w)
	return &corev1.MarkdownDocument{
		Blocks: protoBlocks(blocks, w),
	}
}

func protoBlocks(blocks []Block, w *workTracker) []*corev1.MarkdownBlock {
	if len(blocks) == 0 {
		return nil
	}
	out := make([]*corev1.MarkdownBlock, len(blocks))
	for i, b := range blocks {
		switch b.Kind {
		case BlockParagraph:
			out[i] = &corev1.MarkdownBlock{
				Kind: &corev1.MarkdownBlock_Paragraph{
					Paragraph: &corev1.MarkdownParagraph{
						Lines:       protoLines(b.Text, w),
						BoldHeading: boldHeadingWork(b.Text, w),
					},
				},
			}
		case BlockCode:
			out[i] = &corev1.MarkdownBlock{
				Kind: &corev1.MarkdownBlock_Code{
					Code: &corev1.MarkdownCodeBlock{
						Lang: b.Lang,
						Text: b.Text,
					},
				},
			}
		case BlockHeading:
			out[i] = &corev1.MarkdownBlock{
				Kind: &corev1.MarkdownBlock_Heading{
					Heading: &corev1.MarkdownHeading{
						Level: int32(b.Level),
						Spans: protoSpans(parseSpans([]rune(b.Text), w)),
					},
				},
			}
		case BlockRule:
			out[i] = &corev1.MarkdownBlock{
				Kind: &corev1.MarkdownBlock_Rule{
					Rule: &corev1.MarkdownRule{},
				},
			}
		case BlockQuote:
			out[i] = &corev1.MarkdownBlock{
				Kind: &corev1.MarkdownBlock_Quote{
					Quote: &corev1.MarkdownQuote{
						Blocks: protoBlocks(b.Blocks, w),
					},
				},
			}
		case BlockList:
			items := make([]*corev1.MarkdownListItem, len(b.Items))
			loose := false
			for k, it := range b.Items {
				rawLines, pbLines := parseLinesBoth(it.Text, w)
				if !loose {
					if strings.ContainsRune(it.Text, '\n') {
						loose = true
					} else if len(rawLines) == 1 && shownWidth(rawLines[0]) > LooseOver {
						loose = true
					} else if len(rawLines) > 1 {
						width := 0
						for _, sp := range rawLines {
							width += shownWidth(sp)
						}
						if width > LooseOver {
							loose = true
						}
					}
				}
				var task corev1.MarkdownTaskState
				switch it.Task {
				case TaskTodo:
					task = corev1.MarkdownTaskState_MARKDOWN_TASK_STATE_TODO
				case TaskDone:
					task = corev1.MarkdownTaskState_MARKDOWN_TASK_STATE_DONE
				}
				items[k] = &corev1.MarkdownListItem{
					Lines:    pbLines,
					Task:     task,
					Children: protoBlocks(it.Children, w),
				}
			}
			out[i] = &corev1.MarkdownBlock{
				Kind: &corev1.MarkdownBlock_List{
					List: &corev1.MarkdownList{
						Ordered: b.Ordered,
						Start:   int32(b.Start),
						Loose:   loose,
						Items:   items,
					},
				},
			}
		case BlockTable:
			cols := len(b.Head)
			if cols == 0 || cols > maxTableCols || len(b.Rows) > maxTableCells/cols {
				raw := tableFallbackText(b, w)
				out[i] = &corev1.MarkdownBlock{
					Kind: &corev1.MarkdownBlock_Paragraph{
						Paragraph: &corev1.MarkdownParagraph{
							Lines:       protoLines(raw, w),
							BoldHeading: boldHeadingWork(raw, w),
						},
					},
				}
				continue
			}
			head := make([]*corev1.MarkdownTableCell, cols)
			for c, raw := range b.Head {
				w.step()
				_, pbLines := parseLinesBoth(raw, w)
				uLen := utf16Len(raw)
				head[c] = &corev1.MarkdownTableCell{
					Lines:  pbLines,
					Nowrap: uLen > 0 && uLen <= 12,
				}
			}
			align := make([]corev1.MarkdownTableAlign, len(b.Align))
			for c, a := range b.Align {
				w.step()
				switch a {
				case AlignLeft:
					align[c] = corev1.MarkdownTableAlign_MARKDOWN_TABLE_ALIGN_LEFT
				case AlignCenter:
					align[c] = corev1.MarkdownTableAlign_MARKDOWN_TABLE_ALIGN_CENTER
				case AlignRight:
					align[c] = corev1.MarkdownTableAlign_MARKDOWN_TABLE_ALIGN_RIGHT
				default:
					align[c] = corev1.MarkdownTableAlign_MARKDOWN_TABLE_ALIGN_UNSPECIFIED
				}
			}
			hasQty := make([]bool, cols)
			nonNumeric := make([]bool, cols)
			for c := 0; c < cols && c < len(align); c++ {
				w.step()
				if align[c] != corev1.MarkdownTableAlign_MARKDOWN_TABLE_ALIGN_UNSPECIFIED {
					nonNumeric[c] = true
				}
			}
			rows := make([]*corev1.MarkdownTableRow, len(b.Rows))
			for rIdx, row := range b.Rows {
				w.step()
				cells := make([]*corev1.MarkdownTableCell, len(row))
				for cIdx, raw := range row {
					w.step()
					rawLines, pbLines := parseLinesBoth(raw, w)
					if cIdx < cols && !nonNumeric[cIdx] && len(rawLines) > 0 {
						var sp []Span
						if len(rawLines) == 1 {
							sp = rawLines[0]
						} else {
							sp = parseSpans([]rune(raw), w)
						}
						v := trimRunes([]rune(shownSpanText(sp, w)), w)
						if !blankCells[string(v)] {
							if quantity(v, w) {
								hasQty[cIdx] = true
							} else {
								nonNumeric[cIdx] = true
							}
						}
					}
					uLen := utf16Len(raw)
					cells[cIdx] = &corev1.MarkdownTableCell{
						Lines:  pbLines,
						Nowrap: uLen > 0 && uLen <= 12,
					}
				}
				rows[rIdx] = &corev1.MarkdownTableRow{Cells: cells}
			}
			numeric := make([]bool, cols)
			for c := 0; c < cols; c++ {
				w.step()
				if !nonNumeric[c] && hasQty[c] {
					numeric[c] = true
				}
			}
			out[i] = &corev1.MarkdownBlock{
				Kind: &corev1.MarkdownBlock_Table{
					Table: &corev1.MarkdownTable{
						Head:    head,
						Align:   align,
						Rows:    rows,
						Numeric: numeric,
					},
				},
			}
		}
	}
	return out
}

func protoLines(text string, w *workTracker) []*corev1.MarkdownLine {
	_, pb := parseLinesBoth(text, w)
	return pb
}

func parseLinesBoth(text string, w *workTracker) ([][]Span, []*corev1.MarkdownLine) {
	if text == "" {
		return nil, nil
	}
	lines := mathLinesRunes([]rune(text), w)
	raw := make([][]Span, len(lines))
	pb := make([]*corev1.MarkdownLine, len(lines))
	for i, l := range lines {
		sp := parseSpans(l, w)
		raw[i] = sp
		pb[i] = &corev1.MarkdownLine{Spans: protoSpans(sp)}
	}
	return raw, pb
}

func protoSpans(spans []Span) []*corev1.MarkdownSpan {
	if len(spans) == 0 {
		return nil
	}
	out := make([]*corev1.MarkdownSpan, len(spans))
	for i, s := range spans {
		switch s.Kind {
		case SpanText:
			out[i] = &corev1.MarkdownSpan{Kind: &corev1.MarkdownSpan_Text{Text: s.Text}}
		case SpanCode:
			out[i] = &corev1.MarkdownSpan{Kind: &corev1.MarkdownSpan_Code{Code: s.Text}}
		case SpanMath:
			out[i] = &corev1.MarkdownSpan{
				Kind: &corev1.MarkdownSpan_Math{
					Math: &corev1.MarkdownMathSpan{
						DisplayText: s.Text,
						Source:      s.Source,
					},
				},
			}
		case SpanBold:
			out[i] = &corev1.MarkdownSpan{
				Kind: &corev1.MarkdownSpan_Bold{
					Bold: &corev1.MarkdownSpanList{Spans: protoSpans(s.Children)},
				},
			}
		case SpanItalic:
			out[i] = &corev1.MarkdownSpan{
				Kind: &corev1.MarkdownSpan_Italic{
					Italic: &corev1.MarkdownSpanList{Spans: protoSpans(s.Children)},
				},
			}
		case SpanStrike:
			out[i] = &corev1.MarkdownSpan{
				Kind: &corev1.MarkdownSpan_Strike{
					Strike: &corev1.MarkdownSpanList{Spans: protoSpans(s.Children)},
				},
			}
		case SpanLink:
			out[i] = &corev1.MarkdownSpan{
				Kind: &corev1.MarkdownSpan_Link{
					Link: &corev1.MarkdownLinkSpan{
						Text: s.Text,
						Href: s.Href,
					},
				},
			}
		case SpanRef:
			out[i] = &corev1.MarkdownSpan{
				Kind: &corev1.MarkdownSpan_Ref{
					Ref: &corev1.MarkdownRefSpan{
						Text:   s.Text,
						Target: s.Target,
					},
				},
			}
		}
	}
	return out
}
