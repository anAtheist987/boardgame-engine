package wire

type Policy struct {
	Level     Level        `json:"level"`
	Overrides map[ID]Level `json:"overrides"`
	Enabled   bool         `json:"enabled"`
	Orders    []Order      `json:"orders"`
}
type Order struct {
	Kind   ID     `json:"kind"`
	Source ID     `json:"source"`
	Field  ID     `json:"field"`
	Op     ID     `json:"op"`
	Value  Scalar `json:"value"`
}
type Channel struct {
	ID        ID   `json:"id"`
	Kind      ID   `json:"kind"`
	Members   []ID `json:"members"`
	Window    ID   `json:"window"`
	Remaining *Nat `json:"remaining"`
}
type Message struct {
	MessageID Pos    `json:"messageId"`
	Window    ID     `json:"window"`
	Seat      ID     `json:"seat"`
	Text      string `json:"text"`
}
type Ack struct {
	CommandID string `json:"commandId"`
}
type StatusData struct {
	LeaseMs   Nat       `json:"leaseMs"`
	Delegated bool      `json:"delegated"`
	Policy    Policy    `json:"policy"`
	Channels  []Channel `json:"channels"`
}
type ActivityData struct {
	LeaseMs Nat `json:"leaseMs"`
	Ack     Ack `json:"ack"`
}
type ConfigureData struct {
	Policy Policy `json:"policy"`
	Ack    Ack    `json:"ack"`
}
type RevokeData struct {
	Delegated bool `json:"delegated"`
	Ack       Ack  `json:"ack"`
}
type SendData struct {
	MessageID Pos `json:"messageId"`
	Ack       Ack `json:"ack"`
}
type InboxData struct {
	Messages []Message `json:"messages"`
	After    Nat       `json:"after"`
}

func (StatusData) wireData()    {}
func (ActivityData) wireData()  {}
func (ConfigureData) wireData() {}
func (RevokeData) wireData()    {}
func (SendData) wireData()      {}
func (InboxData) wireData()     {}
