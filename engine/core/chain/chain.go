// Package chain names what wants pass to each other: a tuple, and the channel
// it goes through.
package chain

// Tuple is the object type a Chan carries.
type Tuple any

// Chan is the channel type wants are connected by.
type Chan chan Tuple
