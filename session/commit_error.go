package session

import "fmt"

// CommitError retains an already completed generation's immutable append, so
// callers can retry persistence without invoking the model again. Receipt keeps
// acknowledged commit evidence even if an ancillary operation also failed.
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
