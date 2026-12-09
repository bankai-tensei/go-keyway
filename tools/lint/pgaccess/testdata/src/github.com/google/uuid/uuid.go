// Package uuid is a stub of github.com/google/uuid for analysistest.
package uuid

type UUID [16]byte

func NewV7() (UUID, error) { return UUID{}, nil }
