---
title: Quickstart
description: Stream a reply into a Go program, click a button and print each tree.
sidebar:
  icon: terminal
---

You need [Go 1.26](https://go.dev/dl/) or later. No Node, no API key.

## Create the module

```sh
mkdir openui-counter
cd openui-counter
go mod init example.com/openui-counter
go get github.com/Aniket-508/openui-go/openui-lang
```

## Describe your components

A LibrarySpec lists the components a model may use. This one has a column, text and a button. Save it as `library.json`:

```json library.json
{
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
}
```

Each component's `properties` order is the order the model writes its arguments in, so `Button("Add", …)` sets `label`. See [LibrarySpec](/library-spec).

## Write the program

Save this as `main.go`. The chunks stand in for a model's streamed reply.

```go main.go
package main

import (
	"fmt"
	"log"
	"os"

	openuilang "github.com/Aniket-508/openui-go/openui-lang"
)

func main() {
	spec, err := os.ReadFile("library.json")
	if err != nil {
		log.Fatal(err)
	}
	lib, err := openuilang.ParseLibrary(spec)
	if err != nil {
		log.Fatal(err)
	}

	stream := openuilang.NewStream(lib)
	page := openuilang.NewRuntime(lib)

	// This counter only redraws. Print each change once.
	var last string
	serve := func(effects []openuilang.Effect) {
		for _, effect := range effects {
			if _, ok := effect.(openuilang.RedrawEffect); !ok {
				log.Fatalf("unexpected effect: %T", effect)
			}
			tree, _ := page.Tree()
			if text := string(openuilang.MarshalJSON(tree)); text != last {
				fmt.Println(text)
				last = text
			}
		}
	}

	// Feed the model's reply as it arrives. Each chunk gives a valid tree.
	for _, chunk := range []string{
		"root = Stack([label, add])\n$count = 0\n",
		`label = Text("Clicked " + $count + " times")` + "\n",
		`add = Button("Add", @Set($count, $count + 1))`,
	} {
		serve(page.SetProgram(stream.Push(chunk), true))
	}

	// Install the final parse before letting queries start.
	serve(page.SetProgram(stream.End(), true))
	serve(page.EndStream())

	// A click runs the plan the button's action prop holds.
	tree, _ := page.Tree()
	add := tree.Prop("children").(openuilang.List)[1].(*openuilang.Element)
	serve(page.Act("Add", "", add.Prop("action").(*openuilang.Plan)))
}
```

`stream.End()` finishes parsing. `page.EndStream()` lets queries start. For a whole program instead of a stream, `serve(page.SetProgram(p, false))` starts queries immediately; skip `EndStream()`. This counter only needs redraws. A host with queries or events [handles those effects too](/runtime).

## Run it

```sh
go run .
```

```text
{"type":"Stack","props":{"children":[]}}
{"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Clicked 0 times"}}]}}
{"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Clicked 0 times"}},{"type":"Button","props":{"label":"Add","action":{"steps":1}}}]}}
{"type":"Stack","props":{"children":[{"type":"Text","props":{"text":"Clicked 1 times"}},{"type":"Button","props":{"label":"Add","action":{"steps":1}}}]}}
```

`root` arrives first and names `label` and `add` before they exist. A reference to a statement that hasn't arrived renders nothing until it does, which is why the first tree is empty. The last line is after the click: `$count` is 1 and nothing left the process.

## Draw it

`Runtime.Tree` returns `*Element` values: `Name` is the component, `Props` holds the props in positional order, and `Statement` names the statement the element was written as. Key your widget state by `Statement`, so focus and typed text survive the next chunk.

Prop values are `String`, `Number`, `Bool`, `List`, `*Map`, `*Element`, `*Plan` (a button's action) and `Binding` (an input bound to a `$variable`), or `nil` for null.

For a full renderer, see [openui-mygo](https://openui-mygo.vercel.app): native widgets for the 42 official components, built on this package.
