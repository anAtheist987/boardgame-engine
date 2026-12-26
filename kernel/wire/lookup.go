package wire

type Entry struct {
	Ref    string   `json:"ref"`
	Scheme string   `json:"scheme"`
	Path   []string `json:"path"`
	Title  string   `json:"title"`
	Pages  []Pos    `json:"pages"`
	Kind   string   `json:"kind"`
	Text   string   `json:"text"`
	Xrefs  []string `json:"xrefs"`
	Amends []string `json:"amends"`
	Flags  []string `json:"flags"`
	Hash   string   `json:"hash"`
}
type Citation struct {
	Ref     string `json:"ref"`
	Edition string `json:"edition"`
	Locator string `json:"locator"`
}
type Ruling struct {
	ID         string     `json:"id"`
	Game       string     `json:"game"`
	Question   string     `json:"question"`
	Decision   *string    `json:"decision"`
	SourceTier string     `json:"sourceTier"`
	Citations  []Citation `json:"citations"`
	Status     string     `json:"status"`
	Affects    Refs       `json:"affects"`
	Tests      []string   `json:"tests"`
}
type Hit struct {
	Ref   string `json:"ref"`
	Title string `json:"title"`
}
type ChainStep struct {
	RuleRef   Refs   `json:"ruleRef"`
	Operation ID     `json:"operation"`
	Before    Fields `json:"before"`
	After     Fields `json:"after"`
}
type RuleData struct {
	Entry     Entry    `json:"entry"`
	Errata    []Entry  `json:"errata"`
	FAQ       []Entry  `json:"faq"`
	Rulings   []Ruling `json:"rulings"`
	Effective Refs     `json:"effective"`
}
type GrepData struct {
	Hits []Hit `json:"hits"`
}
type WhyData struct {
	RuleRef Refs        `json:"ruleRef"`
	Chain   []ChainStep `json:"chain"`
	Rulings []Ruling    `json:"rulings"`
}

func (RuleData) wireData() {}
func (GrepData) wireData() {}
func (WhyData) wireData()  {}
