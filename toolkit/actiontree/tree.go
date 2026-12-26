// Package actiontree validates and expands a seat's lazy action prefixes.
// The public toolkit and game.Grammar share the same wire-level walker.
package actiontree

import "bge.invalid/engine/kernel/actiontree"

const PageSize = actiontree.PageSize

// Choice is one discrete option with a stable ID and display label.
type Choice = actiontree.Choice

// Branch describes one next slot. For discrete choices supply Choices, or
// Count and At for random access in strictly increasing ID order. At must
// return legal choices for every index in [0, Count). Subsets use Choices
// in server order. Integer slots take neither.
type Branch = actiontree.Branch

// Tree binds one authorized snapshot. Next must be pure. It gets a detached,
// slot-checked prefix. Return (nil,nil) only at a legal leaf. Return a cited
// rejection for a cross-slot violation, including after a ranged step.
// Every discrete choice must be extendible by construction. The helper never
// searches the remaining product for a witness. Order versions cursor ordering.
type Tree = actiontree.Tree
