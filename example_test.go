package rx_test

import (
	"context"
	"fmt"

	"github.com/yaudahsi/rx"
)

func ExampleTree() {
	tree := rx.New[string]()
	tree.Add("/users/:id", "user detail")
	tree.Add("/files/*path", "static file")

	m, _ := tree.Lookup("/users/42")
	fmt.Println(m.Value, m.Params.Get("id"))

	f, _ := tree.Lookup("/files/docs/readme.md")
	fmt.Println(f.Value, f.Params.Get("path"))

	// Output:
	// user detail 42
	// static file /docs/readme.md
}

func ExampleMap() {
	// rx.Map is a drop-in replacement for map[string]any in route tables.
	routes := rx.New[any]()
	routes.Add("/health", func() string { return "ok" })
	routes.Add("/users/:id", func(id string) string { return "user " + id })

	m, ok := routes.Lookup("/users/7")
	if !ok {
		fmt.Println("not found")
		return
	}
	fn := m.Value.(func(string) string)
	fmt.Println(fn(m.Params.Get("id")))

	// Output:
	// user 7
}

func ExampleWithParams() {
	tree := rx.New[string]()
	tree.Add("/users/:id", "detail")
	m, _ := tree.Lookup("/users/42")

	ctx := rx.WithParams(context.Background(), m.Params)
	fmt.Println(rx.ParamsFromContext(ctx).Get("id"))

	// Output:
	// 42
}

func ExampleTree_Walk() {
	tree := rx.New[string]()
	tree.Add("/health", "ok")
	tree.Add("/users/:id", "user")

	tree.Walk(func(pattern, value string) bool {
		fmt.Println(pattern, "->", value)
		return true
	})

	// Output:
	// /health -> ok
	// /users/:id -> user
}
