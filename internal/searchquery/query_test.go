package searchquery

import "testing"

func TestParseFieldBooleanAndBareText(t *testing.T) {
	query, err := Parse(`agent:codex AND "ask history"`)
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}

	and, ok := query.Root.(*Binary)
	if !ok || and.Op != "AND" {
		t.Fatalf("root = %#v, want AND binary", query.Root)
	}
	left, ok := and.Left.(*Term)
	if !ok {
		t.Fatalf("left = %#v, want term", and.Left)
	}
	if left.Field != "agent" || left.Value != "codex" {
		t.Fatalf("left term = %+v, want agent:codex", left)
	}
	right, ok := and.Right.(*Term)
	if !ok {
		t.Fatalf("right = %#v, want term", and.Right)
	}
	if right.Field != "" || right.Value != "ask history" || !right.Phrase {
		t.Fatalf("right term = %+v, want quoted bare phrase", right)
	}
}

func TestParseNotAndOrPrecedence(t *testing.T) {
	query, err := Parse(`agent:claude OR NOT kind:tool_use AND project:/proj/app`)
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}

	root, ok := query.Root.(*Binary)
	if !ok || root.Op != "OR" {
		t.Fatalf("root = %#v, want OR binary", query.Root)
	}
	right, ok := root.Right.(*Binary)
	if !ok || right.Op != "AND" {
		t.Fatalf("right = %#v, want AND binary", root.Right)
	}
	if _, ok := right.Left.(*Not); !ok {
		t.Fatalf("right.left = %#v, want NOT", right.Left)
	}
}

func TestParseWildcardAndParentheses(t *testing.T) {
	query, err := Parse(`(tool_name:Read OR tool_name:Write) AND project:/Users/nathan/*`)
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}

	root, ok := query.Root.(*Binary)
	if !ok || root.Op != "AND" {
		t.Fatalf("root = %#v, want AND binary", query.Root)
	}
	term, ok := root.Right.(*Term)
	if !ok {
		t.Fatalf("right = %#v, want term", root.Right)
	}
	if !term.Wildcard || term.Field != "project" {
		t.Fatalf("term = %+v, want wildcard project term", term)
	}
}

func TestParseMalformedParenthesis(t *testing.T) {
	_, err := Parse(`agent:codex AND (history`)
	if err == nil {
		t.Fatal("Parse returned nil error for unclosed parenthesis")
	}
}
