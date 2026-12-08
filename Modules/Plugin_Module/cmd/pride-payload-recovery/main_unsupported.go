//go:build !linux

package main

import "log"

func main() {
	log.Fatal("pride-payload-recovery is supported only on Linux")
}
