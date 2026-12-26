// Package turn is a private, stateful command loop for one delegate relay.
//
// # Customizing the text shell
//
// Supply Hooks in ShellConfig, or set bgecmd.Options.Turn when composing a
// binary. Set Match to recognize a title by public features of a seat view.
// A nil Match selects every view. The shell remembers the selection for
// follow-up commands such as show that can run without another view. A
// nonmatching view keeps the ordinary shell and its Situation callback.
//
// Hooks receive only projected data. Treat it as read-only. Event renders a
// log entry or preview (return "" to omit it). Board fills next with stable
// keys and display values, comparing with previous and calling show for each
// change. The shell limits the output and reports missing keys as gone.
// The board command always shows the complete projection.
//
// Option receives the ordinary combined label while walking a tree. For a
// range its option contains the attempted path. Label finishes each listed
// action given the menu heading and combined label. Inline opens a sole
// branch and previews menus up to the small-branch limit. CompleteCode names
// an extra rejection code for expansion beyond a leaf. A successful preview
// is still required. No hook selects an action or authorizes a write.
//
// Intro adds lines before the situation at the first decision where it
// returns a nonempty result. Return nil while waiting for setup. The
// lines are remembered as shown until the next --full refresh.
//
// Help is one line about the title's extra words. It follows Intro, where the
// game is known; the general turn --help names no title.
//
// Languages and Command apply to the binary before a seat is bound.
// Languages enables --lang. Use the CLI
// language when supported, otherwise the first language in the list.
// Command handles extra words using only public information. Return nil
// for an unknown command. Here is a sample glossary command.
//
//	turn.Hooks{
//	    Languages: []string{"en", "fr"},
//	    Help: "Use glossary WORD [--lang en|fr].",
//	    Command: func(words []string, lang string) []string {
//	        if len(words) == 2 && words[0] == "glossary" {
//	            return glossary(words[1], lang)
//	        }
//	        return nil
//	    },
//	}
package turn

import "bge.invalid/engine/kernel/wire"

// Hooks customizes one title's text presentation. Every field is optional.
type Hooks struct {
	// Names supplies additional search terms in either language.
	Names func(wire.Action) string
	// Chinese binds localized display functions to a projected view. It may
	// receive an empty view for a cached preview. Paths remain opaque to turn.
	Chinese          func(wire.View) *Chinese
	zh               *Chinese
	Match            func(wire.View) bool
	Event            func(wire.VisibleEvent) string
	Board            func(v wire.View, previous, next map[string]string, show func(string))
	Option           func(wire.ActionNode, wire.Option, string) string
	Label            func(action wire.Action, heading, label string) string
	Inline           bool
	CompleteCode     string
	Intro, Situation func(v wire.View, seat, lang string) []string
	Languages        []string
	Command          func(words []string, lang string) []string
	Help             string
	// FirstSight opts into direct small menus and card explanations. Return
	// exact public catalog names in priority order, options before hand and
	// newly printed public objects. Use only the supplied projection and
	// listed paths. A submenu may have no view. Never infer hidden cards.
	// Command(["card", name], lang) supplies the actual wording.
	FirstSight func(view wire.View, seat, lang string, paths []wire.Path, reply string) []string
}

func (h Hooks) language(lang string) string {
	if lang == "" && len(h.Languages) > 0 {
		return h.Languages[0]
	}
	return lang
}

func (s *shell) hooks() Hooks {
	h := s.cfg.Hooks.selected(s.mem.Custom)
	if s.zh != nil {
		h.zh = s.zh
		h.Event = s.zh.Event
		h.Board = s.zh.Board
		h.Label = nil
	}
	return h
}

func (h Hooks) selected(matched bool) Hooks {
	if h.Match != nil && !matched {
		return Hooks{}
	}
	return h
}

// Chinese renders the title-specific parts of the text shell. Option gets
// the localized parent label. Range values are printed by the shell.
type Chinese struct {
	Option func(wire.ActionNode, wire.Option, string) string
	Kind   func(string) string
	Phase  func([]string) string
	Slot   func(string, wire.Path) string
	Event  func(wire.VisibleEvent) string
	Board  func(wire.View, map[string]string, map[string]string, func(string))
	Rows   func(wire.View) []string
}

func (s *shell) localize(v wire.View, matched bool) {
	s.zh = nil
	if h := s.cfg.Hooks.selected(matched); s.cfg.Lang == "zh" && h.Chinese != nil {
		s.zh = h.Chinese(v)
	}
}

func (h Hooks) option(n wire.ActionNode, o wire.Option, path wire.Path, parent string) string {
	if h.zh != nil {
		return h.zh.Option(n, o, parent)
	}
	label := parent
	if n.Completeness != "ranged" {
		label = carryLabel(path, parent, o.Label)
	}
	if h.Option != nil {
		return h.Option(n, o, label)
	}
	return label
}
