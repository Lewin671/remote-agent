package markdown

import (
	"strings"
	"unicode"
)

// SafeHref returns the trimmed URL and true if and only if url is a valid
// http(s):// web address without whitespace or ASCII control characters.
// javascript:, data:, file:, and local paths are rejected so they never become clickable links.
func SafeHref(url string) (string, bool) {
	return safeHrefWork(url, nil)
}

func safeHrefWork(url string, w *workTracker) (string, bool) {
	u := trimRunes([]rune(url), w)
	var rest int
	switch {
	case hasPrefixFoldASCII(u, "https://"):
		rest = 8
	case hasPrefixFoldASCII(u, "http://"):
		rest = 7
	default:
		return "", false
	}
	if len(u) <= rest {
		return "", false
	}
	for _, c := range u {
		if isSpace(c, w) || isAsciiControl(c) {
			return "", false
		}
	}
	return string(u), true
}

func hasPrefixFoldASCII(text []rune, prefix string) bool {
	if len(text) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := text[i]
		if c >= 'A' && c <= 'Z' {
			c += 0x20
		}
		if c != rune(prefix[i]) {
			return false
		}
	}
	return true
}

// InlineSpans parses inline Markdown (`code`, **bold**, *italic*, _italic_,
// ~~strike~~, $math$, [links](target), <https://autolinks>, bare URLs).
func InlineSpans(text string) []Span {
	return parseSpans([]rune(text), nil)
}

// ShownText returns what spans display once Markdown delimiters are stripped.
func ShownText(spans []Span) string {
	var out strings.Builder
	appendShown(spans, &out)
	return out.String()
}

func appendShown(spans []Span, out *strings.Builder) {
	for _, s := range spans {
		switch s.Kind {
		case SpanText, SpanCode, SpanMath, SpanLink, SpanRef:
			out.WriteString(s.Text)
		case SpanBold, SpanItalic, SpanStrike:
			appendShown(s.Children, out)
		}
	}
}

// CommonMark link separators are space, tab and CR/LF, not general Unicode whitespace.
func isLinkSpace(c rune) bool {
	return c == ' ' || c == '\t' || isLinkLineEnd(c)
}

func isLinkLineEnd(c rune) bool {
	return c == '\n' || c == '\r'
}

func isAsciiPunct(c rune) bool {
	return (c >= 0x21 && c <= 0x2F) || (c >= 0x3A && c <= 0x40) ||
		(c >= 0x5B && c <= 0x60) || (c >= 0x7B && c <= 0x7E)
}

func isAsciiControl(c rune) bool {
	return c < 0x20 || c == 0x7F
}

func unescapeDest(text []rune, start, end int, w *workTracker) string {
	if start >= end {
		return ""
	}
	var out []rune
	hasEscape := false
	from := start
	for i := start; i < end; {
		w.step()
		if text[i] == '\\' && i+1 < end && isAsciiPunct(text[i+1]) {
			if !hasEscape {
				out = make([]rune, 0, end-start)
				hasEscape = true
			}
			out = append(out, text[from:i]...)
			out = append(out, text[i+1])
			i += 2
			from = i
		} else {
			i++
		}
	}
	if !hasEscape {
		return string(text[start:end])
	}
	out = append(out, text[from:end]...)
	return string(out)
}

func skipWsNoBlankLine(text []rune, start int, w *workTracker) int {
	pos := start
	newlines := 0
	for pos < len(text) && isLinkSpace(text[pos]) {
		w.step()
		c := text[pos]
		if isLinkLineEnd(c) {
			newlines++
			if newlines >= 2 {
				return -1
			}
			if c == '\r' && pos+1 < len(text) && text[pos+1] == '\n' {
				pos++
			}
		}
		pos++
	}
	return pos
}

func scanAngleDest(text []rune, pos int, w *workTracker) (destStart, destEnd, nextPos int, ok bool) {
	destStart = pos + 1
	i := destStart
	for i < len(text) {
		w.step()
		c := text[i]
		if c == '>' {
			return destStart, i, i + 1, true
		}
		if c == '<' || isLinkLineEnd(c) {
			return 0, 0, 0, false
		}
		if c == '\\' && i+1 < len(text) && isAsciiPunct(text[i+1]) {
			i += 2
		} else {
			i++
		}
	}
	return 0, 0, 0, false
}

func scanTitle(text []rune, pos int, w *workTracker) int {
	opener := text[pos]
	closer := opener
	if opener == '(' {
		closer = ')'
	}
	justSawNewline := false
	i := pos + 1
	for i < len(text) {
		w.step()
		c := text[i]
		if c == '\\' {
			justSawNewline = false
			if i+1 < len(text) && isAsciiPunct(text[i+1]) {
				i += 2
			} else {
				i++
			}
			continue
		}
		if c == closer {
			return i + 1
		}
		if opener == '(' && c == '(' {
			return -1
		}
		if isLinkLineEnd(c) {
			if justSawNewline {
				return -1
			}
			justSawNewline = true
			if c == '\r' && i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
			i++
			continue
		}
		if !isLinkSpace(c) {
			justSawNewline = false
		}
		i++
	}
	return -1
}

func parseLinkTail(text []rune, afterDest int, w *workTracker) int {
	pos := skipWsNoBlankLine(text, afterDest, w)
	if pos < 0 || pos >= len(text) {
		return -1
	}
	if text[pos] == ')' {
		return pos
	}
	if pos == afterDest {
		return -1
	}
	c := text[pos]
	if c != '"' && c != '\'' && c != '(' {
		return -1
	}
	afterTitle := scanTitle(text, pos, w)
	if afterTitle < 0 {
		return -1
	}
	closePos := skipWsNoBlankLine(text, afterTitle, w)
	if closePos >= 0 && closePos < len(text) && text[closePos] == ')' {
		return closePos
	}
	return -1
}

func parseLeadingSpaceTarget(text []rune, openParen int, w *workTracker) (end, destStart, destEnd int, ok bool) {
	pos := skipWsNoBlankLine(text, openParen+1, w)
	if pos < 0 || pos >= len(text) {
		return 0, 0, 0, false
	}
	if text[pos] == ')' {
		return pos, pos, pos, true
	}
	if text[pos] == '<' {
		ds, de, nextPos, found := scanAngleDest(text, pos, w)
		if !found {
			return 0, 0, 0, false
		}
		tailEnd := parseLinkTail(text, nextPos, w)
		if tailEnd >= 0 {
			return tailEnd, ds, de, true
		}
		return 0, 0, 0, false
	}
	depth := 0
	j := pos
	valid := true
	for j < len(text) {
		w.step()
		c := text[j]
		if c == '\\' && j+1 < len(text) && isAsciiPunct(text[j+1]) {
			j += 2
			continue
		}
		if c == '(' {
			depth++
			j++
		} else if c == ')' {
			if depth == 0 {
				return j, pos, j, true
			}
			depth--
			j++
		} else if isLinkSpace(c) {
			break
		} else if isAsciiControl(c) {
			valid = false
			break
		} else {
			j++
		}
	}
	if valid && depth == 0 && j > pos && j < len(text) && isLinkSpace(text[j]) {
		tailEnd := parseLinkTail(text, j, w)
		if tailEnd >= 0 {
			return tailEnd, pos, j, true
		}
	}
	c := text[pos]
	if c == '"' || c == '\'' || c == '(' {
		afterTitle := scanTitle(text, pos, w)
		if afterTitle >= 0 {
			closePos := skipWsNoBlankLine(text, afterTitle, w)
			if closePos >= 0 && closePos < len(text) && text[closePos] == ')' {
				return closePos, pos, pos, true
			}
		}
	}
	return 0, 0, 0, false
}

type linkEnd struct {
	close     int
	end       int
	destStart int
	destEnd   int
	auto      bool
}

// inlineLinks indexes link delimiters once in linear time from right to left,
// while also bounding failed angle/title/leading-space lookaheads via dead horizons.
func inlineLinks(text []rune, w *workTracker) map[int]linkEnd {
	links := make(map[int]linkEnd)
	closeIdx := -1
	end := -1
	destStart := -1
	destEnd := -1
	validTarget := false
	pendingValid := false
	pendingEnd := -1
	pendingDestStart := -1
	pendingDestEnd := -1
	angle := -1
	space := len(text)
	newline := len(text)
	var parenStack []int
	unmatchedOpens := 0
	barrier := len(text)
	barrierIsWs := false

	// Track whether any '>' or ')' even exists ahead to prevent repeated failed forward scans
	// on inputs like "[x](<".repeat(n) or "[x](/a \"".repeat(n).
	hasRightParen := false
	for i := len(text) - 1; i >= 0; i-- {
		w.step()
		c := text[i]
		if c == '[' {
			if closeIdx > i+1 && closeIdx < newline && validTarget {
				links[i] = linkEnd{close: closeIdx, end: end, destStart: destStart, destEnd: destEnd, auto: false}
			}
		} else if c == '<' && angle >= 0 && angle < space {
			prefix := 0
			if startsWithAt(text, "https://", i+1) {
				prefix = 8
			} else if startsWithAt(text, "http://", i+1) {
				prefix = 7
			}
			if prefix > 0 && angle > i+1+prefix {
				links[i] = linkEnd{close: angle, end: angle, auto: true}
			}
		}
		if c == ']' {
			closeIdx = i
			if i+1 < len(text) && text[i+1] == '(' && pendingValid {
				validTarget = true
				end = pendingEnd
				destStart = pendingDestStart
				destEnd = pendingDestEnd
			} else {
				validTarget = false
			}
		}
		pendingValid = false
		if c == '(' && !escapedAt(text, i, w) {
			if i > 0 && text[i-1] == ']' && hasRightParen {
				if i+1 < len(text) && isLinkSpace(text[i+1]) {
					if e, ds, de, ok := parseLeadingSpaceTarget(text, i, w); ok {
						pendingValid = true
						pendingEnd = e
						pendingDestStart = ds
						pendingDestEnd = de
					}
				} else if i+1 < len(text) && text[i+1] == '<' {
					if angle > i+1 {
						if ds, de, nextPos, ok := scanAngleDest(text, i+1, w); ok {
							if tailEnd := parseLinkTail(text, nextPos, w); tailEnd >= 0 {
								pendingValid = true
								pendingEnd = tailEnd
								pendingDestStart = ds
								pendingDestEnd = de
							}
						}
					}
				} else if len(parenStack) > 0 {
					ci := parenStack[len(parenStack)-1]
					pendingValid = true
					pendingEnd = ci
					pendingDestStart = i + 1
					pendingDestEnd = ci
				} else if unmatchedOpens == 0 && barrierIsWs && barrier < len(text) {
					if tailEnd := parseLinkTail(text, barrier, w); tailEnd >= 0 {
						pendingValid = true
						pendingEnd = tailEnd
						pendingDestStart = i + 1
						pendingDestEnd = barrier
					}
				}
			}
			if len(parenStack) > 0 {
				parenStack = parenStack[:len(parenStack)-1]
			} else {
				unmatchedOpens++
			}
		} else if c == ')' && !escapedAt(text, i, w) {
			hasRightParen = true
			parenStack = append(parenStack, i)
		}
		if c == '>' {
			angle = i
		}
		if isSpace(c, w) {
			space = i
		}
		if isLinkSpace(c) {
			parenStack = parenStack[:0]
			unmatchedOpens = 0
			barrier = i
			barrierIsWs = true
		} else if isAsciiControl(c) {
			parenStack = parenStack[:0]
			unmatchedOpens = 0
			barrier = i
			barrierIsWs = false
		}
		if c == '\n' {
			newline = i
		}
	}
	return links
}

func bareUrl(raw []rune, w *workTracker) []rune {
	paren := 0
	bracket := 0
	for _, c := range raw {
		w.step()
		switch c {
		case '(':
			paren--
		case ')':
			paren++
		case '[':
			bracket--
		case ']':
			bracket++
		}
	}
	end := len(raw)
	for end > 0 {
		w.step()
		c := raw[end-1]
		if c == ')' && paren > 0 {
			paren--
		} else if c == ']' && bracket > 0 {
			bracket--
		} else {
			switch c {
			case '.', ',', ';', ':', '!', '?', '\'', '"', '*', '_', '~':
			default:
				if schemeOnly(raw[:end]) {
					return nil
				}
				return raw[:end]
			}
		}
		end--
	}
	return nil
}

func schemeOnly(url []rune) bool {
	return (len(url) == 8 && hasPrefixFoldASCII(url, "https://")) ||
		(len(url) == 7 && hasPrefixFoldASCII(url, "http://"))
}

func endsBareUrl(c rune, w *workTracker) bool {
	if isSpace(c, w) || c == '<' || c == '>' {
		return true
	}
	return (c >= 0x2010 && c <= 0x2027) || (c >= 0x3000 && c <= 0x303F) || (c >= 0xFF00 && c <= 0xFFEF)
}

func isWordOfAnyScript(c rune) bool {
	return c == '_' || unicode.IsLetter(c) || unicode.IsNumber(c)
}

type markKind uint8

const (
	markTicks markKind = iota
	markBold
	markStar
	markUnder
	markStruck
	markBracket
	markAutolink
	markBare
)

type foundMark struct {
	mark       markKind
	at         int
	end        int
	innerStart int
	innerEnd   int
}

// doubled scans d d ... d d on one line. Bold also admits paired single stars.
// deadBold memoizes outer positions known to fail to close before '\n'/EOF so
// adversarial sequences like "**a * ".repeat(n) stay strictly O(N).
func doubled(t []rune, at int, d rune, dead *[]bool, w *workTracker) (int, int, bool) {
	if at+1 >= len(t) || t[at+1] != d {
		return 0, 0, false
	}
	var visited []int
	j := at + 2
	for j < len(t) && t[j] != '\n' {
		w.step()
		if dead != nil && len(*dead) == len(t) && (*dead)[j] {
			break
		}
		visited = append(visited, j)
		if t[j] != d {
			j++
			continue
		}
		if j+1 < len(t) && t[j+1] == d {
			if j > at+2 {
				return at + 2, j, true
			}
			return 0, 0, false
		}
		if d != '*' {
			return 0, 0, false
		}
		start := j
		j++
		for j < len(t) && t[j] != '*' && t[j] != '\n' {
			w.step()
			j++
		}
		if j <= start+1 || j >= len(t) || t[j] != '*' {
			break
		}
		j++
	}
	if dead != nil && len(visited) > 8 {
		if len(*dead) == 0 {
			*dead = make([]bool, len(t))
		}
		for _, p := range visited {
			(*dead)[p] = true
		}
	}
	return 0, 0, false
}

func single(t []rune, at int, d rune, word func(rune) bool, deadUntil *int, w *workTracker) (int, int, bool) {
	if deadUntil != nil && at < *deadUntil {
		return 0, 0, false
	}
	if at > 0 && word(t[at-1]) {
		return 0, 0, false
	}
	if at+1 >= len(t) || t[at+1] == d || isSpace(t[at+1], w) {
		return 0, 0, false
	}
	j := at + 2
	for j < len(t) && t[j] != d && t[j] != '\n' {
		w.step()
		j++
	}
	if j >= len(t) || t[j] != d {
		// No delimiter exists between at+2 and j (either '\n' or EOF).
		if deadUntil != nil && j > *deadUntil {
			*deadUntil = j
		}
		return 0, 0, false
	}
	if j+1 < len(t) && word(t[j+1]) {
		return 0, 0, false
	}
	return at + 1, j, true
}

type inlineDeadState struct {
	bold         []bool
	struck       []bool
	starNoClose  int
	underNoClose int
}

func markAt(t []rune, at int, dead *inlineDeadState, w *workTracker) (foundMark, bool) {
	c := t[at]
	switch c {
	case '`':
		end := at + 1
		for end < len(t) && t[end] == '`' {
			w.step()
			end++
		}
		return foundMark{mark: markTicks, at: at, end: end, innerStart: at, innerEnd: end}, true
	case '*':
		if s, e, ok := doubled(t, at, '*', &dead.bold, w); ok {
			return foundMark{mark: markBold, at: at, end: e + 2, innerStart: s, innerEnd: e}, true
		}
		if s, e, ok := single(t, at, '*', func(r rune) bool { return isAsciiWord(r) || r == '*' }, &dead.starNoClose, w); ok {
			return foundMark{mark: markStar, at: at, end: e + 1, innerStart: s, innerEnd: e}, true
		}
	case '_':
		if s, e, ok := single(t, at, '_', isWordOfAnyScript, &dead.underNoClose, w); ok {
			return foundMark{mark: markUnder, at: at, end: e + 1, innerStart: s, innerEnd: e}, true
		}
	case '~':
		if s, e, ok := doubled(t, at, '~', &dead.struck, w); ok {
			return foundMark{mark: markStruck, at: at, end: e + 2, innerStart: s, innerEnd: e}, true
		}
	case '[':
		return foundMark{mark: markBracket, at: at, end: at + 1, innerStart: at, innerEnd: at + 1}, true
	case '<':
		n := 0
		if startsWithAt(t, "<https://", at) {
			n = 9
		} else if startsWithAt(t, "<http://", at) {
			n = 8
		}
		if n > 0 {
			return foundMark{mark: markAutolink, at: at, end: at + n, innerStart: at, innerEnd: at + n}, true
		}
	case 'h':
		n := 0
		if startsWithAt(t, "https://", at) {
			n = 8
		} else if startsWithAt(t, "http://", at) {
			n = 7
		}
		if n > 0 && (at == 0 || !(isAsciiWord(t[at-1]) || t[at-1] == '/')) {
			end := at + n
			for end < len(t) && !endsBareUrl(t[end], w) {
				end++
			}
			if end > at+n {
				return foundMark{mark: markBare, at: at, end: end, innerStart: at, innerEnd: end}, true
			}
		}
	}
	return foundMark{}, false
}

func parseSpans(text []rune, w *workTracker) []Span {
	var out []Span
	var plain []rune
	flushPlain := func() {
		if len(plain) > 0 {
			s := string(plain)
			if len(out) > 0 && out[len(out)-1].Kind == SpanText {
				out[len(out)-1].Text += s
			} else {
				out = append(out, Span{Kind: SpanText, Text: s})
			}
			plain = plain[:0]
		}
	}
	add := func(sp Span) {
		flushPlain()
		out = append(out, sp)
	}

	ranges := mathRanges(text, false, w)
	mathAt := make(map[int]mathRange, len(ranges))
	for _, r := range ranges {
		mathAt[r.start] = r
	}
	masked := maskMath(text, ranges, w)
	links := inlineLinks(masked, w)

	closers := make(map[int]int)
	nextTick := make(map[int]int)
	for i := len(text); i > 0; {
		i--
		w.step()
		if text[i] != '`' {
			continue
		}
		start := i
		for start > 0 && text[start-1] == '`' {
			w.step()
			start--
		}
		length := i - start + 1
		if later, ok := nextTick[length]; ok {
			closers[start] = later
		}
		nextTick[length] = start
		i = start
	}

	var dead inlineDeadState
	last := 0
	from := 0
	for from < len(text) {
		w.step()
		if formula, ok := mathAt[from]; ok {
			if from > last {
				plain = append(plain, text[last:from]...)
			}
			add(Span{
				Kind:   SpanMath,
				Text:   mathTextWork(formula.source, w),
				Source: formula.source,
			})
			from = formula.end
			last = from
			continue
		}
		m, ok := markAt(masked, from, &dead, w)
		if !ok {
			from++
			continue
		}
		at := m.at
		from = m.end
		escapedTick := m.mark == markTicks && escapedAt(text, at, w)
		if at > last {
			cut := at
			if escapedTick {
				cut = at - 1
			}
			plain = append(plain, text[last:cut]...)
		}
		resume := -1
		switch m.mark {
		case markTicks:
			n := m.end - at
			if end, hasCloser := closers[at]; !escapedTick && hasCloser {
				add(Span{Kind: SpanCode, Text: string(text[at+n : end])})
				resume = end + n
			} else {
				plain = append(plain, text[m.innerStart:m.innerEnd]...)
			}
		case markBold:
			add(Span{Kind: SpanBold, Children: parseSpans(text[m.innerStart:m.innerEnd], w)})
		case markStar, markUnder:
			add(Span{Kind: SpanItalic, Children: parseSpans(text[m.innerStart:m.innerEnd], w)})
		case markStruck:
			add(Span{Kind: SpanStrike, Children: parseSpans(text[m.innerStart:m.innerEnd], w)})
		case markBare:
			url := bareUrl(text[m.innerStart:m.innerEnd], w)
			if len(url) > 0 {
				s := string(url)
				add(Span{Kind: SpanLink, Text: s, Href: s})
				resume = at + len(url)
			} else {
				plain = append(plain, text[m.innerStart:m.innerEnd]...)
			}
		case markBracket, markAutolink:
			if link, hasLink := links[at]; hasLink {
				label := string(text[at+1 : link.close])
				target := label
				if !link.auto {
					target = unescapeDest(text, link.destStart, link.destEnd, w)
				}
				if href, safe := safeHrefWork(target, w); safe {
					add(Span{Kind: SpanLink, Text: label, Href: href})
				} else {
					add(Span{Kind: SpanRef, Text: label, Target: target})
				}
				resume = link.end + 1
			} else {
				plain = append(plain, text[m.innerStart:m.innerEnd]...)
			}
		}
		if resume >= 0 {
			last = resume
			from = resume
		} else {
			last = m.end
		}
	}
	if last < len(text) {
		plain = append(plain, text[last:]...)
	}
	flushPlain()
	return out
}
