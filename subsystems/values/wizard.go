package values

type TriggerPrefix string

const (
	PrefixNone    TriggerPrefix = ""
	PrefixTable   TriggerPrefix = "@"
	PrefixColumn  TriggerPrefix = "#"
	PrefixKeyword TriggerPrefix = "/"
)

type OptionItem struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Detail      string `json:"detail"`
	Badge       string `json:"badge"`
	Group       string `json:"group"`
	Recommended bool   `json:"recommended"`
	Selected    bool   `json:"selected"`
}

type WizardStep struct {
	ID            string        `json:"id"`
	Title         string        `json:"title"`
	Prompt        string        `json:"prompt"`
	Prefix        TriggerPrefix `json:"prefix"`
	MultiSelect   bool          `json:"multiSelect"`
	AllowFreeText bool          `json:"allowFreeText"`
	Filter        string        `json:"filter"`
	Cursor        int           `json:"cursor"`
	Options       []OptionItem  `json:"options"`
	SelectedIDs   []string      `json:"selectedIDs"`
}

type BuilderSnapshot struct {
	Input        string        `json:"input"`
	ActivePrefix TriggerPrefix `json:"activePrefix"`
	Step         *WizardStep   `json:"step"`
	Spec         QuerySpec     `json:"spec"`
	PreviewSQL   string        `json:"previewSQL"`
	Chips        []ClauseChip  `json:"chips"`
	Trail        []string      `json:"trail"`
}
