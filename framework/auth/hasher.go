/*
Purpose:
This file implements standard, secure password hashing for the GoStack framework using Bcrypt.

Philosophy:
Password security is non-negotiable. We favor the standard, battle-tested bcrypt algorithm
with configurable hashing cost (work factor). We abstract this behind the contract.Hasher
interface, permitting mock hashing under tests and supporting future algorithm upgrades
without modifying controller credentials logic.

Architecture:
Part of the auth package. Implements contract.Hasher.

Choice:
We chose bcrypt for password hashing because of its built-in resistance to brute-force
hardware attacks via adaptive work factor scaling.
*/
package auth

import (
	"errors"

	"golang.org/x/crypto/bcrypt"
)

const (
	// DefaultBcryptCost is the production work factor for bcrypt hashing (PAR-15).
	DefaultBcryptCost = 12
	// MaxBcryptPasswordBytes is bcrypt's maximum input length before truncation/rejection.
	MaxBcryptPasswordBytes = 72
)

// ErrPasswordTooLong is returned when a password exceeds bcrypt's 72-byte limit (PAR-15).
var ErrPasswordTooLong = errors.New("auth: password exceeds bcrypt 72-byte limit")

// BcryptHasher implements contract.Hasher using the standard bcrypt package.
type BcryptHasher struct {
	cost int
}

// NewBcryptHasher constructs a new BcryptHasher with a specified cost factor.
// If cost <= 0, it defaults to DefaultBcryptCost (12).
func NewBcryptHasher(cost int) *BcryptHasher {
	if cost <= 0 {
		cost = DefaultBcryptCost
	}
	return &BcryptHasher{cost: cost}
}

// Hash generates a secure bcrypt hash of a plain text string.
// Passwords exceeding MaxBcryptPasswordBytes (72 bytes) return ErrPasswordTooLong.
func (h *BcryptHasher) Hash(plain string) (string, error) {
	if len(plain) > MaxBcryptPasswordBytes {
		return "", ErrPasswordTooLong
	}
	bytes, err := bcrypt.GenerateFromPassword([]byte(plain), h.cost)
	if err != nil {
		return "", err
	}
	return string(bytes), nil
}

// Verify compares a plain text password against a hash in constant time.
// Passwords exceeding MaxBcryptPasswordBytes (72 bytes) are rejected.
func (h *BcryptHasher) Verify(plain, hashed string) bool {
	if len(plain) > MaxBcryptPasswordBytes {
		return false
	}
	err := bcrypt.CompareHashAndPassword([]byte(hashed), []byte(plain))
	return err == nil
}

// NeedsRehash reports whether hashed was produced with a lower cost than h.cost
// (or cannot be parsed as a valid bcrypt hash) and should be rehashed on login (PAR-15).
func (h *BcryptHasher) NeedsRehash(hashed string) bool {
	cost, err := bcrypt.Cost([]byte(hashed))
	if err != nil {
		return true
	}
	return cost < h.cost
}
