//go:build !linux

package main

import "log"

func main() {
	log.Fatal("pride-payload-broker is supported only on Linux")
}
