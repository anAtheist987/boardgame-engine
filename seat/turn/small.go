package turn

// A short menu can still be collapsed by the ordinary walk when its
// choices have submenus of their own. Keep its children from that same
// bounded walk. No additional host calls or speculative actions.
type smallMenu struct {
	small    bool
	children []*node
}

// Group consecutive leaves by immediate choice. Preserve the normal
// "show" branch for a choice that would itself need more than eight lines.
func (m smallMenu) group(lines []shownLine, depth int) []shownLine {
	var out []shownLine
	for len(lines) > 0 {
		first := lines[0].leaves[0].action.Path
		if len(first) <= depth {
			return nil
		}
		n := 1
		for n < len(lines) {
			path := lines[n].leaves[0].action.Path
			if len(path) <= depth || !sameStep(first[depth], path[depth]) {
				break
			}
			n++
		}
		if n <= branchLines {
			out = append(out, lines[:n]...)
		} else {
			var branch *node
			for _, c := range m.children {
				if sameStep(c.Path[depth], first[depth]) {
					branch = c
					break
				}
			}
			if branch == nil {
				return nil
			}
			out = append(out, shownLine{branch: branch})
		}
		lines = lines[n:]
	}
	return out
}

// Keep the original heading, exact leaf paths and find roots. Never move
// a page boundary or displace another prompt from the menu.
func openSmall(parts []part) {
	room := menuLines
	for _, p := range parts {
		room -= len(p.lines)
		if p.more || p.at.Skip != 0 {
			return
		}
	}
	for i, p := range parts {
		var lines []shownLine
		for _, x := range p.lines {
			if n := len(x.expanded); n > 0 && n <= room+1 {
				lines = append(lines, x.expanded...)
				room -= n - 1
			} else {
				lines = append(lines, x)
			}
		}
		parts[i].lines = lines
	}
}
