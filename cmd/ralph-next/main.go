package main

import (
	"fmt"

	"github.com/bengearig/ralph/internal/names"
	"github.com/bengearig/ralph/internal/version"
)

func main() {
	fmt.Println(names.Binary, version.Get().Version)
}
