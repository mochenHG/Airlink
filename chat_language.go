package main

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Whole-message fallbacks avoid model loops on greetings even when glossary
// hints are disabled. These strings are never injected into prompts.
var chatShortcuts = []GlossaryEntry{
	{"hf", "玩得开心"}, {"have fun", "玩得开心"}, {"gl", "祝你好运"},
	{"glhf", "祝大家好运，玩得开心"}, {"gl hf", "祝大家好运，玩得开心"},
	{"gl & hf", "祝大家好运，玩得开心"}, {"gl&hf", "祝大家好运，玩得开心"},
	{"gg", "打得好"}, {"ggs", "打得不错"}, {"ggwp", "打得好"},
	{"gg wp", "打得好"}, {"wp", "打得漂亮"}, {"nt", "尽力了"},
	{"gj", "干得好"}, {"gj team", "大家干得好"}, {"mb", "我的错"},
	{"ty", "谢谢"}, {"thx", "谢谢"}, {"tysm", "太感谢了"}, {"tyvm", "非常感谢"},
	{"np", "没事"}, {"yw", "不客气"}, {"sry", "抱歉"}, {"nvm", "算了"},
	{"idk", "我不知道"}, {"omw", "我在路上了"}, {"brb", "马上回来"}, {"afk", "挂机"},
	{"спс", "谢谢"}, {"спасибо", "谢谢"}, {"удачи", "祝你好运"},
}

var (
	gridOnly        = regexp.MustCompile(`(?i)^[\[(【]?[a-zа-я]{1,2}\d{1,2}[\])】]?[!?.！。？]*$`)
	chatWord        = regexp.MustCompile(`[\p{L}\p{M}\p{N}_'’@/#.-]+`)
	chatPunctuation = strings.NewReplacer("!", "！", "?", "？", ".", "。")
)

// Restore omitted apostrophes and expand common chat contractions before
// inference. Never rewrite a handle, a component of a word or a URL.
var expansions = map[string]string{
	"hf": "have fun", "glhf": "good luck and have fun", "gl": "good luck",
	"tysm": "thank you so much", "tyvm": "thank you very much", "ty": "thank you", "thx": "thanks",
	"pls": "please", "plz": "please", "sry": "sorry", "idk": "I don't know", "omw": "on my way",
	"спс": "спасибо", "пж": "пожалуйста",
	"im": "I'm", "dont": "don't", "didnt": "didn't", "wont": "won't", "isnt": "isn't",
	"couldnt": "couldn't", "wasnt": "wasn't", "arent": "aren't", "havent": "haven't",
}

// An outgoing English greeting is already in the target language. It should
// not become a technical acronym or an instruction echoed by the model.
func englishGreeting(text string) (string, bool) {
	core := strings.TrimRight(text, "!?！。？.")
	tail := text[len(core):]
	switch strings.ToLower(strings.Join(strings.Fields(core), " ")) {
	case "hf":
		return "Have fun" + tail, true
	case "glhf", "gl hf", "gl&hf", "gl & hf":
		return "Good luck and have fun" + tail, true
	}
	return "", false
}

func shortChat(text string, p PromptOptions) (string, bool) {
	if strings.IndexFunc(text, unicode.IsLetter) < 0 || gridOnly.MatchString(text) {
		return text, true
	}
	core := strings.TrimRight(text, "!?！。？.")
	suffix := text[len(core):]
	key := strings.ToLower(strings.Join(strings.Fields(core), " "))
	// A game-specific user override wins, even for one of our shortcuts.
	for i := len(p.Glossary) - 1; i >= 0; i-- {
		g := p.Glossary[i]
		if strings.EqualFold(key, strings.TrimSpace(g.Term)) && strings.TrimSpace(g.Meaning) != "" {
			// A lowercase English pronoun is not the uppercase game term.
			if g.Term == "HE" && g.Meaning == "高爆弹" && strings.TrimSpace(core) != "HE" {
				continue
			}
			return strings.TrimSpace(g.Meaning) + chatPunctuation.Replace(suffix), true
		}
	}
	for _, g := range chatShortcuts {
		if g.Term == key {
			return g.Meaning + chatPunctuation.Replace(suffix), true
		}
	}
	return "", false
}

func expandChat(text string, p PromptOptions) string {
	if strings.Contains(text, "://") {
		return text
	}
	// Let a custom, possibly multi-word glossary entry match the original text.
	lower := strings.ToLower(text)
	for _, g := range p.Glossary {
		key := strings.ToLower(strings.TrimSpace(g.Term))
		if g.Meaning != "" && (expansions[key] != "" || strings.Contains(key, " ")) && matchesTerm(lower, key) {
			return text
		}
	}
	return chatWord.ReplaceAllStringFunc(text, func(word string) string {
		core := strings.TrimRight(word, ".")
		if expanded, ok := expansions[strings.ToLower(core)]; ok {
			return expanded + word[len(core):]
		}
		return word
	})
}

// Detect template echoes and generation loops. A long valid translation of a
// short message must not be truncated in the middle of a word.
func badLocalOutput(source, result string) bool {
	if result == "" {
		return true
	}
	for _, marker := range []string{"<\uFF5Chy_", "参考下面的翻译：", "只需要输出翻译后的结果", "不要额外解释", "玩家聊天，译成", "保留否定、", "ONLY output the translated result", "Reference the following translations:", "In-game chat in "} {
		if strings.Contains(result, marker) && !strings.Contains(source, marker) {
			return true
		}
	}
	n := utf8.RuneCountInString(source)
	if utf8.RuneCountInString(result) > max(20, n*4+8) {
		return true
	}
	lines := strings.Split(result, "\n")
	if len(lines) > strings.Count(source, "\n")+3 {
		return true
	}
	return false
}
