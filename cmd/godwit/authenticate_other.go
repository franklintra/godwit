//go:build !darwin

package main

// authenticate has no check of the system to ask for here.
func authenticate(string) (bool, error) { return true, nil }
