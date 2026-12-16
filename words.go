package main

// Words are the sentences this layer's own errors say. They default to plain English; the app
// replaces them with its catalog, so an error reads in the person's language wherever it is shown.
// Each is called when the error is read, not when it is made, so a language change takes effect
// at once.
var Words = ErrorWords{
	HostKeyChanged: func(host, expected, got string) string {
		return "SSH host key changed for " + host + ": was " + expected + ", now " + got + ". The connection was refused."
	},
	HostKeyUnknown: func() string { return "first connection to this host: confirm its fingerprint to connect" },
	KeyUnreadable:  func(err string) string { return "cannot read the private key: " + err },
	NoCredentials:  func() string { return "no credentials: set a password or a private key" },
}

// ErrorWords is the set of sentences Words holds.
type ErrorWords struct {
	// HostKeyChanged says a host answered with another key than the pinned one.
	HostKeyChanged func(host, expected, got string) string
	// HostKeyUnknown says a first connection waits for its fingerprint to be confirmed.
	HostKeyUnknown func() string
	// KeyUnreadable says the host's private key did not parse; err is the parser's reason.
	KeyUnreadable func(err string) string
	// NoCredentials says a host has neither a password nor a key.
	NoCredentials func() string
}

// KeyUnreadableError ends a dial whose private key does not parse.
type KeyUnreadableError struct{ Err error }

func (e *KeyUnreadableError) Error() string { return Words.KeyUnreadable(e.Err.Error()) }
func (e *KeyUnreadableError) Unwrap() error { return e.Err }

// NoCredentialsError ends a dial to a host with neither a password nor a key.
type NoCredentialsError struct{}

func (*NoCredentialsError) Error() string { return Words.NoCredentials() }
