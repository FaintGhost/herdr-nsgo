// Package hc is the client side of herdr-core (the hc binary): the JSON-RPC and framed protocol
// and its types, the SSH and local transports that carry it, host-key pinning, and the watchdog
// that notices a dead link.
//
// It knows nothing of the app's screens. What a person reads comes from the app: the package's own
// errors speak through Words, which the app fills from its catalog.
package hc
