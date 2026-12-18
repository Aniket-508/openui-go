package openuilang

import "strings"

// Merge applies an edit-mode patch to a program (spec §7), as lang-core's
// mergeStatements does. A statement in the patch replaces the program's
// statement of the same name in place, a new one is appended, and
// `name = null` deletes one. When the result has a root statement, the
// statements root no longer reaches are dropped; $name declarations always
// stay. Each statement keeps its source text as written.
//
// The patch may come in markdown fences. An empty patch leaves the program
// as it is; an empty program takes the patch.
func Merge(existing, patch string) string {
	old := sourceStatements(existing)
	edits := sourceStatements(stripFences(patch))
	if len(old) == 0 {
		texts := make([]string, len(edits))
		for i, s := range edits {
			texts[i] = s.text
		}
		return strings.Join(texts, "\n")
	}
	if len(edits) == 0 {
		return existing
	}
	var order []string
	byID := make(map[string]sourceStatement, len(old)+len(edits))
	add := func(s sourceStatement) {
		if _, ok := byID[s.id]; !ok {
			order = append(order, s.id)
		}
		byID[s.id] = s
	}
	for _, s := range old {
		add(s)
	}
	for _, s := range edits {
		if _, ok := s.expr.(nullNode); ok {
			if _, had := byID[s.id]; had {
				delete(byID, s.id)
				order = deleteID(order, s.id)
			}
			continue
		}
		add(s)
	}
	reachable := reachableFrom("root", byID)
	var b strings.Builder
	for _, id := range order {
		if reachable != nil && !reachable[id] && !strings.HasPrefix(id, "$") {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(byID[id].text)
	}
	return b.String()
}

// sourceStatement is a statement with its source text, trailing
// whitespace trimmed.
type sourceStatement struct {
	id   string
	expr node
	text string
}

func sourceStatements(input string) []sourceStatement {
	raws := splitStatements(tokenize(input))
	out := make([]sourceStatement, len(raws))
	for i, raw := range raws {
		out[i] = sourceStatement{
			id:   raw.id,
			expr: parseExpression(raw.tokens),
			text: jsTrimEnd(input[raw.start:max(raw.end, raw.start)]),
		}
	}
	return out
}

func deleteID(order []string, id string) []string {
	for i, x := range order {
		if x == id {
			return append(order[:i], order[i+1:]...)
		}
	}
	return order
}

// reachableFrom returns the statements root reaches by reference, root
// included, or nil when there is no root statement.
func reachableFrom(root string, byID map[string]sourceStatement) map[string]bool {
	if _, ok := byID[root]; !ok {
		return nil
	}
	reachable := map[string]bool{root: true}
	queue := []string{root}
	for len(queue) > 0 {
		id := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		walk(byID[id].expr, func(n node) {
			name := ""
			switch n := n.(type) {
			case refNode:
				name = n.name
			case resultNode:
				name = n.name
			default:
				return
			}
			if _, ok := byID[name]; ok && !reachable[name] {
				reachable[name] = true
				queue = append(queue, name)
			}
		})
	}
	return reachable
}
