package client

import (
	"slices"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

// These are display strings for the built-in trial only. A title supplies
// its own captions. Neither the indexed entry nor the seat view is edited.
const trialRule = "DEMO:rules#1"

type trialText struct {
	move, title, opening, reason, enter string
}

var trial = map[string]trialText{
	"en": {
		move: "Finish", title: "Finish the demo",
		opening: "This demo has one seat. ",
		reason:  "When the game starts, your only move is Finish, which ends the game right away.",
		enter:   "After typing your choice, press Enter.",
	},
	"zh": {
		move: "结束试玩", title: "结束试玩",
		opening: "这是单人试玩局。",
		reason:  "开局后只有一步可选：结束试玩。确认后本局随即结束。",
		enter:   "输入编号 → 按回车继续 (Enter)",
	},
}

func (o Output) trial() trialText {
	if text, ok := trial[o.Lang]; ok {
		return text
	}
	return trial["en"]
}

func (o Output) DemoIntro() string {
	if !o.Plain {
		return o.line("DEMO.intro")
	}
	return o.line("DEMO.intro", "Finish", o.trial().move)
}

func (o Output) moveLabel(n wire.ActionNode, opt wire.Option, rev int64) string {
	if opt.ID == "finish" && slices.Contains(n.Slot.RuleRef, trialRule) {
		return o.trial().move
	}
	return o.optionLabel(opt, rev)
}

func (o Output) displayEntry(entry wire.Entry) wire.Entry {
	if entry.Ref == trialRule {
		text := o.trial()
		entry.Title, entry.Text = text.title, text.opening+text.reason
	}
	return entry
}

func (o Output) displayContents(game, text string) string {
	if game == "demo" && o.Human {
		return strings.Replace(text, trial["en"].title, o.bilingual(o.trial().title, trial["en"].title), 1)
	}
	return text
}
