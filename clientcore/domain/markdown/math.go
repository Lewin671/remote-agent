package markdown

import "strings"

var mathSymbols = map[string]string{
	"times":      "×",
	"cdot":       "·",
	"div":        "÷",
	"pm":         "±",
	"le":         "≤",
	"leq":        "≤",
	"ge":         "≥",
	"geq":        "≥",
	"ne":         "≠",
	"neq":        "≠",
	"approx":     "≈",
	"to":         "→",
	"rightarrow": "→",
	"Rightarrow": "⇒",
	"infty":      "∞",
	"sum":        "∑",
	"prod":       "∏",
	"alpha":      "α",
	"beta":       "β",
	"gamma":      "γ",
	"delta":      "δ",
	"epsilon":    "ε",
	"zeta":       "ζ",
	"eta":        "η",
	"theta":      "θ",
	"iota":       "ι",
	"kappa":      "κ",
	"lambda":     "λ",
	"mu":         "μ",
	"nu":         "ν",
	"xi":         "ξ",
	"omicron":    "ο",
	"pi":         "π",
	"rho":        "ρ",
	"sigma":      "σ",
	"tau":        "τ",
	"upsilon":    "υ",
	"phi":        "φ",
	"chi":        "χ",
	"psi":        "ψ",
	"omega":      "ω",
	"Gamma":      "Γ",
	"Delta":      "Δ",
	"Theta":      "Θ",
	"Lambda":     "Λ",
	"Xi":         "Ξ",
	"Pi":         "Π",
	"Sigma":      "Σ",
	"Upsilon":    "Υ",
	"Phi":        "Φ",
	"Psi":        "Ψ",
	"Omega":      "Ω",
	"varepsilon": "ϵ",
	"vartheta":   "ϑ",
	"varpi":      "ϖ",
	"varrho":     "ϱ",
	"varsigma":   "ς",
	"varphi":     "ϕ",
	"%":          "%",
	"{":          "{",
	"}":          "}",
	"_":          "_",
	"$":          "$",
	"!":          "",
	",":          " ",
	";":          " ",
	":":          " ",
	" ":          " ",
	"quad":       " ",
	"qquad":      " ",
	"enspace":    " ",
	"thinspace":  " ",
	"left":       "",
	"right":      "",
}

var mathFormats = map[string]bool{
	"text":         true,
	"textrm":       true,
	"textnormal":   true,
	"textbf":       true,
	"textit":       true,
	"mathrm":       true,
	"mathbf":       true,
	"mathit":       true,
	"mathsf":       true,
	"mathtt":       true,
	"mathnormal":   true,
	"operatorname": true,
}

var mathSuperscript = map[rune]string{
	'0': "⁰", '1': "¹", '2': "²", '3': "³", '4': "⁴", '5': "⁵", '6': "⁶", '7': "⁷", '8': "⁸", '9': "⁹",
	'+': "⁺", '-': "⁻", '=': "⁼", '(': "⁽", ')': "⁾", 'i': "ⁱ", 'n': "ⁿ",
	'a': "ᵃ", 'b': "ᵇ", 'c': "ᶜ", 'd': "ᵈ", 'e': "ᵉ", 'f': "ᶠ", 'g': "ᵍ", 'h': "ʰ", 'j': "ʲ", 'k': "ᵏ",
	'l': "ˡ", 'm': "ᵐ", 'o': "ᵒ", 'p': "ᵖ", 'r': "ʳ", 's': "ˢ", 't': "ᵗ", 'u': "ᵘ", 'v': "ᵛ", 'w': "ʷ",
	'x': "ˣ", 'y': "ʸ", 'z': "ᶻ",
	'A': "ᴬ", 'B': "ᴮ", 'D': "ᴰ", 'E': "ᴱ", 'G': "ᴳ", 'H': "ᴴ", 'I': "ᴵ", 'J': "ᴶ", 'K': "ᴷ", 'L': "ᴸ",
	'M': "ᴹ", 'N': "ᴺ", 'O': "ᴼ", 'P': "ᴾ", 'R': "ᴿ", 'T': "ᵀ", 'U': "ᵁ", 'V': "ⱽ", 'W': "ᵂ", '−': "⁻",
}

var mathSubscript = map[rune]string{
	'0': "₀", '1': "₁", '2': "₂", '3': "₃", '4': "₄", '5': "₅", '6': "₆", '7': "₇", '8': "₈", '9': "₉",
	'+': "₊", '-': "₋", '=': "₌", '(': "₍", ')': "₎",
	'a': "ₐ", 'e': "ₑ", 'h': "ₕ", 'i': "ᵢ", 'j': "ⱼ", 'k': "ₖ", 'l': "ₗ", 'm': "ₘ", 'n': "ₙ", 'o': "ₒ",
	'p': "ₚ", 'r': "ᵣ", 's': "ₛ", 't': "ₜ", 'u': "ᵤ", 'v': "ᵥ", 'x': "ₓ", '−': "₋",
}

func mathGrouped(v string, w *workTracker) string {
	for _, r := range v {
		if strings.ContainsRune("+-*/=<>×·÷±≤≥≠≈→⇒^_", r) || isSpace(r, w) {
			return "(" + v + ")"
		}
	}
	return v
}

// MathText converts a LaTeX formula into readable Unicode text, falling back
// to the verbatim source whenever the syntax is unsupported.
func MathText(source string) string {
	return mathTextWork(source, nil)
}

func mathTextWork(source string, w *workTracker) string {
	if s, ok := simplifyMathWork(source, w); ok {
		return s
	}
	return source
}

// SimplifyMath returns the simplified Unicode text and true, or ("", false) when unsupported.
func SimplifyMath(source string) (string, bool) {
	return simplifyMathWork(source, nil)
}

type mathParser struct {
	source []rune
	i      int
	valid  bool
	w      *workTracker
}

func simplifyMathWork(source string, w *workTracker) (string, bool) {
	p := mathParser{
		source: []rune(source),
		valid:  true,
		w:      w,
	}
	result := p.sequence(0, false)
	if !p.valid || p.i != len(p.source) {
		return "", false
	}
	var out strings.Builder
	space := false
	for _, c := range result {
		if isSpace(c, w) {
			space = out.Len() > 0
		} else {
			if space {
				out.WriteByte(' ')
			}
			out.WriteRune(c)
			space = false
		}
	}
	return out.String(), true
}

func (p *mathParser) argument(depth int, required bool) string {
	for p.i < len(p.source) && isSpace(p.source[p.i], p.w) {
		p.i++
	}
	if p.i < len(p.source) && p.source[p.i] == '{' {
		p.i++
		return p.sequence(depth+1, true)
	}
	if required || p.i >= len(p.source) || p.source[p.i] == '}' || p.source[p.i] == '^' || p.source[p.i] == '_' {
		p.valid = false
		return ""
	}
	return p.atom(depth + 1)
}

func (p *mathParser) atom(depth int) string {
	p.w.step()
	if depth > MaxDepth {
		p.valid = false
		return ""
	}
	c := p.source[p.i]
	p.i++
	if c == '{' {
		return p.sequence(depth+1, true)
	}
	if c == '\\' {
		start := p.i
		for p.i < len(p.source) && ((p.source[p.i] >= 'a' && p.source[p.i] <= 'z') || (p.source[p.i] >= 'A' && p.source[p.i] <= 'Z')) {
			p.w.step()
			p.i++
		}
		if p.i == start && p.i < len(p.source) {
			p.i++
		}
		command := string(p.source[start:p.i])
		if mathFormats[command] {
			return p.argument(depth, true)
		}
		if command == "frac" || command == "dfrac" || command == "tfrac" {
			a := p.argument(depth, true)
			b := p.argument(depth, true)
			return mathGrouped(a, p.w) + "/" + mathGrouped(b, p.w)
		}
		if command == "sqrt" {
			return "√" + mathGrouped(p.argument(depth, true), p.w)
		}
		if sym, ok := mathSymbols[command]; ok {
			return sym
		}
		p.valid = false
		return ""
	}
	if c == '}' || c == '&' || c == '#' || c == '$' {
		p.valid = false
	}
	return string(c)
}

func (p *mathParser) sequence(depth int, group bool) string {
	var out strings.Builder
	for p.valid && p.i < len(p.source) && p.source[p.i] != '}' {
		p.w.step()
		if p.source[p.i] == '^' || p.source[p.i] == '_' {
			mark := p.source[p.i]
			p.i++
			val := p.argument(depth, false)
			mp := mathSubscript
			if mark == '^' {
				mp = mathSuperscript
			}
			runes := []rune(val)
			allMapped := len(runes) > 0
			for _, r := range runes {
				if _, ok := mp[r]; !ok {
					allMapped = false
					break
				}
			}
			if allMapped {
				for _, r := range runes {
					out.WriteString(mp[r])
				}
			} else {
				out.WriteRune(mark)
				out.WriteString(mathGrouped(val, p.w))
			}
		} else {
			out.WriteString(p.atom(depth))
		}
	}
	if group {
		if p.i < len(p.source) && p.source[p.i] == '}' {
			p.i++
		} else {
			p.valid = false
		}
	}
	return out.String()
}

type mathRange struct {
	start  int
	end    int
	source string
}

type mathToken struct {
	at      int
	value   string
	escaped bool
	line    int
}

// mathRanges indexes closing delimiters and matching code runs once in O(N).
func mathRanges(text []rune, singleLineCode bool, w *workTracker) []mathRange {
	var tokens []mathToken
	slashes := 0
	line := 0
	for i := 0; i < len(text); i++ {
		w.step()
		var pair string
		if i+2 <= len(text) {
			pair = string(text[i : i+2])
		}
		if text[i] == '`' {
			end := i + 1
			for end < len(text) && text[end] == '`' {
				w.step()
				end++
			}
			tokens = append(tokens, mathToken{at: i, value: string(text[i:end]), escaped: slashes%2 == 1, line: line})
			i = end - 1
		} else if pair == "$$" || pair == "\\[" || pair == "\\]" || pair == "\\(" || pair == "\\)" {
			tokens = append(tokens, mathToken{at: i, value: pair, escaped: slashes%2 == 1, line: line})
			i++
		} else if text[i] == '$' && (i == 0 || text[i-1] != '$') {
			tokens = append(tokens, mathToken{at: i, value: "$", escaped: slashes%2 == 1, line: line})
		}
		if text[i] == '\n' {
			line++
		}
		if text[i] == '\\' {
			slashes++
		} else {
			slashes = 0
		}
	}
	type tokenKey struct {
		line      int
		lineBound bool
		val       string
	}
	next := make(map[tokenKey]int, len(tokens))
	closeAt := make(map[int]int, len(tokens))
	for idx := len(tokens) - 1; idx >= 0; idx-- {
		w.step()
		t := tokens[idx]
		key := t.value
		if key == "\\[" {
			key = "\\]"
		} else if key == "\\(" {
			key = "\\)"
		}
		lineBound := t.value == "$" || (singleLineCode && len(t.value) > 0 && t.value[0] == '`')
		kLine := 0
		if lineBound {
			kLine = t.line
		}
		if end, ok := next[tokenKey{line: kLine, lineBound: lineBound, val: key}]; ok {
			closeAt[t.at] = end
		}
		// Escaped ticks may close code; escaped math delimiters cannot close math.
		if !t.escaped || (len(t.value) > 0 && t.value[0] == '`') {
			next[tokenKey{line: kLine, lineBound: lineBound, val: t.value}] = t.at
		}
	}
	var out []mathRange
	until := 0
	for _, t := range tokens {
		w.step()
		if t.at < until || t.escaped {
			continue
		}
		end, ok := closeAt[t.at]
		if !ok {
			continue
		}
		if len(t.value) > 0 && t.value[0] == '`' {
			until = end + len([]rune(t.value))
		} else if t.value == "$" {
			if t.at+1 == end || isSpace(text[t.at+1], w) || isSpace(text[end-1], w) {
				continue
			}
			if end+1 < len(text) && text[end+1] >= '0' && text[end+1] <= '9' {
				continue
			}
			content := text[t.at+1 : end]
			hasMathMark := false
			for _, r := range content {
				w.step()
				if r == '\\' || r == '^' || r == '_' {
					hasMathMark = true
					break
				}
			}
			if !hasMathMark {
				continue
			}
			source := string(content)
			if _, ok := simplifyMathWork(source, w); !ok {
				continue
			}
			out = append(out, mathRange{start: t.at, end: end + 1, source: source})
			until = end + 1
		} else if t.value == "$$" || t.value == "\\[" || t.value == "\\(" {
			out = append(out, mathRange{start: t.at, end: end + 2, source: string(text[t.at+2 : end])})
			until = end + 2
		}
	}
	return out
}

func maskMath(text []rune, ranges []mathRange, w *workTracker) []rune {
	if len(ranges) == 0 {
		return text
	}
	chars := make([]rune, len(text))
	copy(chars, text)
	w.add(len(text))
	for _, r := range ranges {
		width := 2
		if text[r.start] == '$' && (r.start+1 >= len(text) || text[r.start+1] != '$') {
			width = 1
		}
		for i := r.start + width; i < r.end; i++ {
			w.step()
			if chars[i] != '\n' {
				chars[i] = 'a'
			}
		}
	}
	return chars
}

func mathParagraphs(lines [][]rune, w *workTracker) map[int]int {
	total := 0
	for i, l := range lines {
		if i > 0 {
			total++
		}
		total += len(l)
	}
	text := make([]rune, 0, total)
	starts := make([]int, 0, total+1)
	ends := make([]int, 0, total+1)
	numbers := make([]int, 0, total+1)
	offset := 0
	for i, line := range lines {
		if i > 0 {
			text = append(text, '\n')
		}
		text = append(text, line...)
		end := offset + len(line)
		first := offset + indentOf(line, w)
		lastNonSpace := 0
		for k := len(line) - 1; k >= 0; k-- {
			if !isSpace(line[k], w) {
				lastNonSpace = k + 1
				break
			}
		}
		last := offset + lastNonSpace
		for j := offset; j <= end; j++ {
			w.step()
			starts = append(starts, first)
			ends = append(ends, last)
			numbers = append(numbers, i)
		}
		offset = end + 1
	}

	var fenceMark rune
	fenceCount := 0
	masked := make([]rune, 0, total)
	for i, line := range lines {
		if i > 0 {
			masked = append(masked, '\n')
		}
		trimmed := trimRunes(line, w)
		if fenceMark != 0 {
			if len(trimmed) >= fenceCount && allRune(trimmed, fenceMark, w) {
				fenceMark = 0
				fenceCount = 0
			}
			for range line {
				w.step()
				masked = append(masked, ' ')
			}
			continue
		}
		if len(trimmed) >= 3 && (trimmed[0] == '`' || trimmed[0] == '~') {
			first := trimmed[0]
			cnt := 0
			for cnt < len(trimmed) && trimmed[cnt] == first {
				w.step()
				cnt++
			}
			if cnt >= 3 {
				fenceMark = first
				fenceCount = cnt
				for range line {
					w.step()
					masked = append(masked, ' ')
				}
				continue
			}
		}
		masked = append(masked, line...)
		w.add(len(line))
	}

	out := make(map[int]int)
	for _, r := range mathRanges(masked, true, w) {
		if !(startsWithAt(text, "$$", r.start) || startsWithAt(text, "\\[", r.start)) {
			continue
		}
		if r.start != starts[r.start] || r.end != ends[r.end-1] {
			continue
		}
		out[numbers[r.start]] = numbers[r.end-1]
	}
	return out
}

func allRune(s []rune, want rune, w *workTracker) bool {
	for _, r := range s {
		w.step()
		if r != want {
			return false
		}
	}
	return true
}

// MathLines splits paragraph or cell text at '\n' except inside a formula.
func MathLines(text string) []string {
	lines := mathLinesRunes([]rune(text), nil)
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = string(l)
	}
	return out
}

func mathLinesRunes(source []rune, w *workTracker) [][]rune {
	rawRanges := mathRanges(source, true, w)
	ranges := make(map[int]mathRange, len(rawRanges))
	for _, r := range rawRanges {
		ranges[r.start] = r
	}
	var lines [][]rune
	start := 0
	for i := 0; i < len(source); {
		w.step()
		if formula, ok := ranges[i]; ok {
			i = formula.end
		} else {
			if source[i] == '\n' {
				lines = append(lines, source[start:i])
				start = i + 1
			}
			i++
		}
	}
	lines = append(lines, source[start:])
	return lines
}
