package main

import (
	_ "embed"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

//go:embed resources/war-thunder-glossary.txt
var glossaryText string

func defaultGlossary() []GlossaryEntry {
	var out []GlossaryEntry
	for line := range strings.SplitSeq(glossaryText, "\n") {
		term, meaning, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			out = append(out, GlossaryEntry{strings.TrimSpace(term), strings.TrimSpace(meaning)})
		}
	}
	return out
}

func isHan(r rune) bool            { return unicode.Is(unicode.Han, r) }
func containsHan(text string) bool { return strings.IndexFunc(text, isHan) >= 0 }
func isCyrillic(r rune) bool       { return unicode.Is(unicode.Cyrillic, r) }
func wordPart(r rune) bool {
	return !isHan(r) && (r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r))
}

// Both inputs must already have matching case. Han and Russian stems permit
// suffixes, whereas an English abbreviation must not hit another word.
func matchesTerm(source, term string) bool {
	if term == "" {
		return false
	}
	if containsHan(term) || strings.IndexFunc(term, isCyrillic) >= 0 {
		return strings.Contains(source, term)
	}
	for start := 0; start < len(source); {
		n := strings.Index(source[start:], term)
		if n < 0 {
			return false
		}
		n += start
		before, _ := utf8.DecodeLastRuneInString(source[:n])
		after, _ := utf8.DecodeRuneInString(source[n+len(term):])
		if before != '@' && !wordPart(before) && !wordPart(after) {
			return true
		}
		_, size := utf8.DecodeRuneInString(source[n:])
		start = n + size
	}
	return false
}

var russianLom = regexp.MustCompile(`(?:^|[^\pL])лом`)

func (p PromptOptions) matchedTerms(text, target string, wt bool) []GlossaryEntry {
	if p.GlossaryDisabled {
		return nil
	}
	return glossaryMatches(text, target, p.Glossary, wt)
}

func glossaryMatches(text, target string, entries []GlossaryEntry, wt bool) []GlossaryEntry {
	lower := strings.ToLower(text)
	foreign := target == "en" || target == "ru"
	var hits []GlossaryEntry
	seen := make(map[string]bool)
	add := func(term, meaning string) {
		key := strings.ToLower(term)
		if !seen[key] && matchesTerm(lower, key) {
			seen[key] = true
			hits = append(hits, GlossaryEntry{term, meaning})
		}
	}
	// Newer user-added definitions override imported preset entries.
	for i := len(entries) - 1; i >= 0; i-- {
		g := entries[i]
		term, meaning := strings.TrimSpace(g.Term), strings.TrimSpace(g.Meaning)
		if term == "" || meaning == "" || target != "zh" && containsHan(meaning) {
			continue
		}
		if wt {
			switch term {
			case "HE":
				if meaning == "高爆弹" && !matchesTerm(text, "HE") {
					continue
				}
			case "лом":
				if !russianLom.MatchString(lower) {
					continue
				}
			case "CAP":
				if matchesTerm(text, "cap") {
					term = "cap"
				}
			}
		}
		add(term, meaning)
	}
	slices.Reverse(hits)
	if foreign && containsHan(text) {
		for _, g := range entries {
			term, meaning := strings.TrimSpace(g.Term), strings.TrimSpace(g.Meaning)
			if !containsHan(meaning) || containsHan(term) || !strings.Contains(text, meaning) {
				continue
			}
			latin := strings.IndexFunc(term, func(r rune) bool { return unicode.Is(unicode.Latin, r) }) >= 0
			cyrillic := strings.IndexFunc(term, isCyrillic) >= 0
			if (target == "en" && latin && !cyrillic) || (target == "ru" && cyrillic && !latin) {
				add(meaning, term)
			}
		}
	}
	// A shorter alias is useful only if it also occurs outside the long phrase.
	if len(hits) < 2 {
		return hits
	}
	var out []GlossaryEntry
	for _, g := range hits {
		short := strings.ToLower(g.Term)
		rest := lower
		for _, longer := range hits {
			long := strings.ToLower(longer.Term)
			if len(long) > len(short) && strings.Contains(long, short) {
				rest = strings.ReplaceAll(rest, long, " ")
			}
		}
		if matchesTerm(rest, short) {
			out = append(out, g)
		}
	}
	return out
}

var langZH = map[string]string{"auto": "自动检测", "en": "英语", "zh": "中文", "ko": "韩语", "ja": "日语", "ru": "俄语"}
var langEN = map[string]string{"en": "English", "zh": "Chinese", "ko": "Korean", "ja": "Japanese", "ru": "Russian"}

func isWarThunderGame(name string) bool {
	game := strings.TrimSpace(name)
	return game == "战争雷霆" || game == "战雷" || game == "战狗" || strings.EqualFold(strings.ReplaceAll(game, " ", ""), "WarThunder")
}

func localPrompt(text, target string, p PromptOptions) string {
	text = strings.TrimSpace(text)
	if langEN[target] == "" {
		target = "zh"
	}
	chinese := target == "zh" || containsHan(text)
	game := strings.TrimSpace(p.GameName)
	wt := isWarThunderGame(game)
	if wt {
		game = "War Thunder"
		if chinese {
			game = "战争雷霆"
		}
	}
	var buf strings.Builder
	buf.WriteString("<\uFF5Chy_begin\u2581of\u2581sentence\uFF5C><\uFF5Chy_User\uFF5C>")
	// With very short source messages a natural-language preamble is often
	// translated verbatim by Hy-MT2. Keep only its native instruction here.
	if game != "" && ((target != "zh" && containsHan(text)) || len(strings.Fields(text)) > 2) {
		if chinese {
			fmt.Fprintf(&buf, "《%s》玩家聊天，译成简短自然的口语，保留否定、数字和坐标。\n\n", game)
		} else {
			fmt.Fprintf(&buf, "In-game chat in %s. Use natural player language. Preserve negation, tone, numbers and map coordinates.\n\n", game)
		}
	}
	terms := p.matchedTerms(text, target, wt)
	if len(terms) > 0 {
		title, format := "Reference the following translations:\n", "%s translates to %s\n"
		if chinese {
			title, format = "参考下面的翻译：\n", "%s 翻译成 %s\n"
		}
		buf.WriteString(title)
		for _, g := range terms {
			fmt.Fprintf(&buf, format, g.Term, g.Meaning)
		}
		buf.WriteString("\n")
	}
	if chinese {
		fmt.Fprintf(&buf, "将以下文本翻译为%s，注意只需要输出翻译后的结果，不要额外解释：\n\n%s", langZH[target], text)
	} else {
		fmt.Fprintf(&buf, "Translate the following text into %s. Note that you should ONLY output the translated result without any additional explanation.\n\n%s", langEN[target], text)
	}
	buf.WriteString("<\uFF5Chy_EOT\uFF5C>")
	return buf.String()
}

func localPayload(text, target string, p PromptOptions) map[string]any {
	return map[string]any{
		"prompt":      localPrompt(text, target, p),
		"temperature": 0.7, "top_k": 20, "top_p": 0.6, "repeat_penalty": 1.05,
		"n_predict": 256, "cache_prompt": false,
	}
}
