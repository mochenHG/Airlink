package main

type Settings struct {
	UI         UIOptions         `json:"ui"`
	API        APIOptions        `json:"api"`
	Local      LocalOptions      `json:"local"`
	WarThunder WarThunderOptions `json:"warThunder"`
	Prompt     PromptOptions     `json:"prompt"`
	Overlay    OverlayOptions    `json:"overlay"`
	Hotkeys    HotkeyOptions     `json:"hotkeys"`
	Region     Region            `json:"region"`
	Behavior   BehaviorOptions   `json:"behavior"`
}

type UIOptions struct {
	Language         string  `json:"language"`
	DarkMode         bool    `json:"darkMode"`
	Animations       bool    `json:"animations"`
	AutoUpdate       bool    `json:"autoUpdate"`
	AccentColor      string  `json:"accentColor"`
	BgColor          string  `json:"bgColor"`
	Wallpaper        string  `json:"wallpaper"`
	WallpaperOpacity float64 `json:"wallpaperOpacity"`
}

// Keep the ranges used by saved profiles even when a control is hidden.
func (s *Settings) limitControls() {
	s.Local.Threads = max(0,s.Local.Threads)
	s.Local.ContextSize = max(512,s.Local.ContextSize)
	s.WarThunder.RecentCount = max(1,s.WarThunder.RecentCount)
	limit(&s.Local.Port,1,65535)
	limit(&s.API.TimeoutSeconds,5,300)
	limit(&s.API.Temperature,0,2)
	limit(&s.API.MaxTokens,64,8192)

	panel := &s.Overlay
	for _, opacity := range []*float64{&s.UI.WallpaperOpacity,&panel.WallpaperOpacity,&panel.BgOpacity} {
		limit(opacity,0,1)
	}
	limit(&s.Behavior.InputOpacity,.3,1)
	limit(&panel.BorderThickness,0,8)
	limit(&panel.CornerRadius,0,48)
	limit(&panel.Padding,0,64)
	limit(&panel.MinFontSize,6,48)
	limit(&panel.FontSize,8,96)
	limit(&panel.AutoHideSeconds,0,60)
}

func limit[T int | float64](field *T, low, high T) {
	*field = min(high, max(low,*field))
}

type APIOptions struct {
	BaseURL         string  `json:"baseUrl"`
	Model           string  `json:"model"`
	APIKeyProtected string  `json:"apiKeyProtected"`
	Detail          string  `json:"detail"`
	MaxTokens       int     `json:"maxTokens"`
	Temperature     float64 `json:"temperature"`
	TimeoutSeconds  int     `json:"timeoutSeconds"`
}

type LocalOptions struct {
	Enabled     bool `json:"enabled"`
	Port        int  `json:"port"`
	ContextSize int  `json:"contextSize"`
	Threads     int  `json:"threads"`
}

type WarThunderOptions struct {
	Enabled      bool   `json:"enabled"`
	BaseURL      string `json:"baseUrl"`
	FilterRadio  bool   `json:"filterRadio"`
	SkipChinese  bool   `json:"skipChinese"`
	Pretranslate bool   `json:"pretranslate"`
	RecentCount  int    `json:"recentCount"`
}

type PromptOptions struct {
	GameName            string          `json:"gameName"`
	SourceLanguage      string          `json:"sourceLanguage"`
	TargetLanguage      string          `json:"targetLanguage"`
	InputSourceLanguage string          `json:"inputSourceLanguage"`
	InputTargetLanguage string          `json:"inputTargetLanguage"`
	Glossary            []GlossaryEntry `json:"glossary"`
	GlossaryDisabled    bool            `json:"glossaryDisabled"`
	OutputMode          string          `json:"outputMode"`
	ExtraInstruction    string          `json:"extraInstruction"`
	SystemPrompt        string          `json:"systemPrompt"`
}

type GlossaryEntry struct {
	Term    string `json:"term"`
	Meaning string `json:"meaning"`
}

type OverlayOptions struct {
	Wallpaper          string  `json:"wallpaper"`
	WallpaperOpacity   float64 `json:"wallpaperOpacity"`
	InputWallpaper     bool    `json:"inputWallpaper"`
	AutoHideSeconds    float64 `json:"autoHideSeconds"`
	BgColor            string  `json:"bgColor"`
	BgOpacity          float64 `json:"bgOpacity"`
	TextColor          string  `json:"textColor"`
	FontFamily         string  `json:"fontFamily"`
	FontSize           float64 `json:"fontSize"`
	Padding            float64 `json:"padding"`
	CornerRadius       float64 `json:"cornerRadius"`
	BorderThickness    float64 `json:"borderThickness"`
	BorderColor        string  `json:"borderColor"`
	TextAlign          string  `json:"textAlign"`
	ShowStatus         bool    `json:"showStatus"`
	TextShadow         bool    `json:"textShadow"`
	AutoScaleFont      bool    `json:"autoScaleFont"`
	OverflowMode       string  `json:"overflowMode"`
	MinFontSize        float64 `json:"minFontSize"`
	VerticalAlign      string  `json:"verticalAlign"`
	ClickThrough       bool    `json:"clickThrough"`
	ExcludeFromCapture bool    `json:"excludeFromCapture"`
}

type HotkeyOptions struct {
	TranslateVK   int `json:"translateVk"`
	TranslateMods int `json:"translateMods"`
	InputVK       int `json:"inputVk"`
	InputMods     int `json:"inputMods"`
	RegionVK      int `json:"regionVk"`
	RegionMods    int `json:"regionMods"`
	ChatVK        int `json:"chatVk"`
	ChatMods      int `json:"chatMods"`
}

type Region struct {
	HasRegion bool `json:"hasRegion"`
	Left      int  `json:"left"`
	Top       int  `json:"top"`
	Right     int  `json:"right"`
	Bottom    int  `json:"bottom"`
}

type BehaviorOptions struct {
	StartMinimized    bool    `json:"startMinimized"`
	ShowStartupWindow bool    `json:"showStartupWindow"`
	InputOpacity      float64 `json:"inputOpacity"`
	ShowLatency       bool    `json:"showLatency"`
	SendAfterCopy     bool    `json:"sendAfterCopy"`
	GameExecutable    string  `json:"gameExecutable"`
}
