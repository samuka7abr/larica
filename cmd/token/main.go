// Command token prints a JWT for a test customer or driver.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/samuka7abr/larica/internal/platform/auth"
)

func main() {
	token, err := issue(os.Args[1:], os.Getenv("JWT_SECRET"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(token)
}

func issue(arguments []string, secret string) (string, error) {
	flags := flag.NewFlagSet("token", flag.ExitOnError)
	customer := flags.String("customer", "alice", "customer ID")
	driver := flags.String("driver", "", "driver ID, instead of a customer")
	ttl := flags.Duration("ttl", time.Hour, "time until the token expires")
	if err := flags.Parse(arguments); err != nil {
		return "", err
	}

	subject, audience := *customer, auth.Customer
	if *driver != "" {
		subject, audience = *driver, auth.Driver
	}
	tokens, err := auth.NewTokens(secret, audience, time.Now)
	if err != nil {
		return "", err
	}
	return tokens.Issue(subject, *ttl)
}
