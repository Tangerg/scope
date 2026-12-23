// Command reconciliation recovers from a lost answer of a tool that writes to a
// remote ledger. It restores the run and settles the call with the receipt that
// the ledger has for it. Without a receipt the outcome stays unknown, so it
// cancels the run and does not repeat the write.
package main
