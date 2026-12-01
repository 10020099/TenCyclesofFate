package main

import (
	"embed"
	"io/fs"
)

//go:embed frontend backend/app/prompts/*.txt
var embeddedAssets embed.FS

func frontendFS() fs.FS {
	f, err := fs.Sub(embeddedAssets, "frontend")
	if err != nil {
		panic(err)
	}
	return f
}

func readPrompt(name string) string {
	b, err := embeddedAssets.ReadFile("backend/app/prompts/" + name)
	if err != nil {
		return ""
	}
	return string(b)
}
