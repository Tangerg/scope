package session

import "fmt"

// CommitError reports that a model call succeeded and that storing its turn
// failed. Append [CommitError.Batch] again instead of repeating the model call.
// [CommitError.Receipt] is not zero if the turn was stored and something else
// failed.
type CommitError struct {
	batch   Batch
	receipt Receipt
	cause   error
}

func (c *CommitError) Error() string {
	receipt := c.batch.Receipt()
	return fmt.Sprintf("session: append %q to conversation %q after model completion: %v", receipt.ID, receipt.ConversationID, c.cause)
}

func (c *CommitError) Unwrap() error    { return c.cause }
func (c *CommitError) Batch() Batch     { return c.batch }
func (c *CommitError) Receipt() Receipt { return c.receipt }
