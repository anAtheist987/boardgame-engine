package turn

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"bge.invalid/engine/kernel/wire"
)

func (c ShellConfig) text(en, zh string) string {
	if c.Lang == "zh" {
		return zh
	}
	return en
}

const zhLastPage = "当前列表已到最后一页，没有更多选项。请运行 bge turn 刷新当前列表。"

func zhAdvice(code string) string {
	switch code {
	case "USAGE":
		return "指令格式不对。请运行 bge turn 查看当前局面，或用 bge turn show N 查看选项。"
	case "NO_RULES":
		return "当前席位没有这条规则简称。请运行 bge turn --full 查看完整清单。"
	case "NOT_YOURS", "LEASE_HELD":
		return "这个席位目前不可操作。请立刻停手，并联系桌主。"
	case "OUTCOME_UNKNOWN":
		return "没收到回执，上一步可能已写入，也可能没有。请运行 bge turn 核实。"
	case "STALE_BASIS":
		return "局面已变动，刚才未写入。请运行 bge turn 查看最新选项。"
	case "CONFIRM_REQUIRED":
		return "刚才未写入。这一步须由玩家本人亲自决定。"
	case "NO_OPTION":
		return "当前没有这个可选项。请运行 bge turn 查看可选列表。"
	case "STATE_UNREADABLE":
		return "席位本地记录无法读写。请先停手，联系桌主处理后再继续。"
	case "INTERNAL", "PROVIDER_FAULT", "cancelled":
		return "刚才处理中断，未能完成。请运行 bge turn 核实当前局面。"
	}
	return "这一步目前走不了，刚才未写入。请运行 bge turn 查看可选项。"
}

func zhTag(tag string) string {
	switch tag {
	case "strategic":
		return "战略"
	case "operational":
		return "战术"
	case "forced":
		return "强制"
	}
	return tag
}

// Keep policy levels and order operands as the exact references set by
// the principal. Never replace an order with an interpretation of it.
func zhPolicy(p wire.Policy) string {
	parts := []string{"已启用 " + p.Level}
	for _, k := range slices.Sorted(maps.Keys(p.Overrides)) {
		parts = append(parts, k+"="+p.Overrides[k])
	}
	for _, o := range p.Orders {
		parts = append(parts, fmt.Sprintf("常设指令 %s %s.%s %s %v", o.Kind, o.Source, o.Field, o.Op, o.Value))
	}
	return strings.Join(parts, "，")
}

func (s *shell) text(e entry, from int) string {
	if s.zh == nil {
		return e.text(from)
	}
	line := e.label
	for _, step := range e.action.Path {
		if step.Number != nil {
			line += fmt.Sprintf(" %s=%d", s.zh.Slot(step.Name, e.action.Path), *step.Number)
		}
	}
	return strings.TrimSpace(line)
}

// On a language change, rebuild just the display labels from the same
// projected expansion. Never renumber choices or replace a seen digest.
func (s *shell) translateMenu() string {
	r, code := s.read(s.request("view"), 0)
	if code != "" {
		return code
	}
	s.localize(r.Data.(wire.ViewData).View, s.mem.Custom)
	h := s.hooks()
	cache := map[string]wire.ActionNode{}
	label := func(prompt wire.Prompt, path wire.Path) (string, string) {
		text := ""
		for i, step := range path {
			q := s.request("expand")
			q.Basis, q.Path = basis(prompt), path[:i]
			key, err := wire.Digest(q)
			if err != nil {
				return "", "INTERNAL"
			}
			n, ok := cache[key]
			if !ok {
				x, code := s.read(q, r.Rev)
				if code != "" {
					return "", code
				}
				n = x.Data.(wire.ExpandData).Node
				cache[key] = n
			}
			choice := wire.Option{Path: path[:i+1]}
			if n.Completeness != "ranged" {
				j := slices.IndexFunc(n.Options, func(o wire.Option) bool { return len(o.Path) > 0 && sameStep(o.Path[len(o.Path)-1], step) })
				if j < 0 {
					return "", "STALE_BASIS"
				}
				choice = n.Options[j]
			}
			text = h.option(n, choice, path[:i], text)
		}
		return text, ""
	}
	// Commit text together, so a rejected read cannot leave a mixed menu.
	pending := map[*string]string{}
	for i := range s.mem.Options {
		o := &s.mem.Options[i]
		if o.Branch != nil {
			pending[&o.Branch.Label], code = label(o.Branch.Prompt, o.Branch.Path)
		} else {
			pending[&o.Label], code = label(o.Prompt, o.Action.Path)
		}
		if code != "" {
			return code
		}
	}
	for _, nodes := range [][]node{s.mem.Rest, s.mem.At} {
		for i := range nodes {
			n := &nodes[i]
			pending[&n.Label], code = label(n.Prompt, n.Path)
			if code != "" {
				return code
			}
		}
	}
	for dst, text := range pending {
		*dst = text
	}
	s.mem.Chinese = s.zh != nil
	return ""
}
