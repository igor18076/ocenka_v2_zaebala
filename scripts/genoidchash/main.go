// Служебная утилита: bcrypt-хеш для Dex staticPasswords.
// Используется только при bootstrap dev-окружения, в runtime не входит.
package main

import (
	"flag"
	"fmt"
	"os"

	"golang.org/x/crypto/bcrypt"
)

func main() {
	password := flag.String("password", os.Getenv("PASSWORD"), "пароль для хеширования")
	cost := flag.Int("cost", 10, "bcrypt cost (10..31)")
	flag.Parse()

	if *password == "" {
		fmt.Fprintln(os.Stderr, "usage: genoidchash -password <value>")
		os.Exit(2)
	}
	if *cost < 10 || *cost > 31 {
		fmt.Fprintln(os.Stderr, "cost must be between 10 and 31")
		os.Exit(2)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(*password), *cost)
	if err != nil {
		fmt.Fprintln(os.Stderr, "bcrypt:", err)
		os.Exit(1)
	}
	fmt.Print(string(hash))
}
