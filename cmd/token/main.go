// Command token prints a JWT for a test customer.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/samuka7abr/larica/internal/platform/auth"
)

func main() {
	customer := flag.String("customer", "alice", "customer ID")
	ttl := flag.Duration("ttl", time.Hour, "time until the token expires")
	flag.Parse()

	tokens, err := auth.NewTokens(os.Getenv("JWT_SECRET"), time.Now)
	if err == nil {
		var token string
		if token, err = tokens.Issue(*customer, *ttl); err == nil {
			fmt.Println(token)
			return
		}
	}
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
