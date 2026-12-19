package openuilang_test

import (
	"encoding/json"
	"fmt"
	"strings"

	openuilang "github.com/Aniket-508/openui-go/openui-lang"
)

// librarySpec is a small LibrarySpec (prompt.md §2): a column, text and a
// button. A component's properties order is its positional order.
const librarySpec = `{
  "id": "demo",
  "version": "1.0.0",
  "root": "Stack",
  "schema": {
    "properties": {
      "Stack": {"$ref": "#/$defs/Stack"},
      "Text": {"$ref": "#/$defs/Text"},
      "Button": {"$ref": "#/$defs/Button"}
    },
    "$defs": {
      "Stack": {
        "type": "object",
        "properties": {"children": {"type": "array"}},
        "required": ["children"]
      },
      "Text": {
        "type": "object",
        "properties": {"text": {"type": "string"}},
        "required": ["text"]
      },
      "Button": {
        "type": "object",
        "properties": {
          "label": {"type": "string"},
          "action": {"$ref": "#/$defs/ActionExpression"}
        },
        "required": ["label"]
      },
      "ActionExpression": {
        "type": "object",
        "properties": {"type": {"type": "string"}, "params": {"type": "object"}},
        "required": ["type"]
      }
    }
  },
  "components": {
    "Stack": {"signature": "Stack(children: any[])", "description": "A column of children"},
    "Text": {"signature": "Text(text: string)", "description": "A run of text"},
    "Button": {"signature": "Button(label: string, action?: ActionExpression)", "description": "A clickable button"}
  }
}`

func library() *openuilang.Library {
	lib, err := openuilang.ParseLibrary([]byte(librarySpec))
	if err != nil {
		panic(err)
	}
	return lib
}

func ExampleParse() {
	p := openuilang.Parse(`root = Stack([title, footer])
title = Text("Hello")`, library())
	fmt.Println(string(openuilang.MarshalJSON(p.Root)))
	fmt.Println("statements:", p.StatementNames())
	fmt.Println("unresolved:", p.Unresolved)
	// Output:
	// {"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Hello"}}]}}
	// statements: [root title]
	// unresolved: [footer]
}

func ExampleStream() {
	s := openuilang.NewStream(library())
	for _, chunk := range []string{"root = Stack([ti", "tle])\ntitle = Text(\"Hel", "lo\")\n"} {
		p := s.Push(chunk)
		fmt.Println(string(openuilang.MarshalJSON(p.Root)), p.Incomplete)
	}
	p := s.End()
	fmt.Println(string(openuilang.MarshalJSON(p.Root)), p.Incomplete)
	// Output:
	// {"type":"Stack","props":{"children":[]}} true
	// {"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Hel"}}]}} true
	// {"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Hello"}}]}} false
	// {"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Hello"}}]}} false
}

func ExampleMerge() {
	program := `root = Stack([title, body])
title = Text("Orders")
body = Text("No orders yet")`
	patch := "title = Text(\"Your orders\")\nbody = null\nroot = Stack([title])"
	fmt.Println(openuilang.Merge(program, patch))
	// Output:
	// root = Stack([title])
	// title = Text("Your orders")
}

func ExampleLibrary_SystemPrompt() {
	prompt := library().SystemPrompt(openuilang.PromptOptions{})
	first, _, _ := strings.Cut(prompt, "\n")
	fmt.Println(first)
	// Output:
	// You are an AI assistant that responds using openui-lang, a declarative UI language. Your ENTIRE response must be valid openui-lang code — no markdown, no explanations, just openui-lang.
}

func ExampleRuntime() {
	lib := library()
	p := openuilang.Parse(`root = Stack([label, Button("Add", @Set($count, $count + 1))])
label = Text("Clicked " + $count + " times")
$count = 0`, lib)

	rt := openuilang.NewRuntime(lib)

	// child returns the i-th child of the evaluated root.
	child := func(i int) *openuilang.Element {
		tree, _ := rt.Tree()
		return tree.Prop("children").(openuilang.List)[i].(*openuilang.Element)
	}
	serve := func(effects []openuilang.Effect) {
		for _, effect := range effects {
			if _, ok := effect.(openuilang.RedrawEffect); !ok {
				panic(fmt.Sprintf("unexpected effect: %T", effect))
			}
			fmt.Println(child(0).Prop("text"))
		}
	}

	// A whole program starts queries immediately. No EndStream is needed.
	serve(rt.SetProgram(p, false))

	// A click runs the plan the button's action prop holds.
	plan := child(1).Prop("action").(*openuilang.Plan)
	serve(rt.Act("Add", "", plan))
	// Output:
	// Clicked 0 times
	// Clicked 1 times
}

func ExampleMessage() {
	// Store arbitrary text as JSON, not in the unescaped marker format.
	data, err := json.Marshal(openuilang.Message{
		Content: `root = Stack([Text("]]>openui:content?x=1")])`,
		Context: openuilang.String("null"),
		End:     true,
	})
	if err != nil {
		panic(err)
	}
	var m openuilang.Message
	if err := json.Unmarshal(data, &m); err != nil {
		panic(err)
	}
	fmt.Println(m.Content)
	fmt.Printf("%q\n", m.Context.(openuilang.String))
	// Output:
	// root = Stack([Text("]]>openui:content?x=1")])
	// "null"
}
