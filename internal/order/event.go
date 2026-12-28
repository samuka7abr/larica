package order

// Event is something the Order service tells the others. The adapters give it
// an ID and turn it into the Kafka contract.
type Event interface{ event() }

// StatusChanged is published in every transition. Previous is empty when the
// order has just been created.
type StatusChanged struct {
	CustomerID        string
	Previous, Current Status
	Reason            CancelReason
}

// PaymentRequested asks Payment to charge the order.
type PaymentRequested struct {
	CustomerID  string
	AmountCents int64
}

// RefundRequested asks Payment to return the money.
type RefundRequested struct {
	PaymentID   string
	AmountCents int64
	Reason      CancelReason
}

func (StatusChanged) event()    {}
func (PaymentRequested) event() {}
func (RefundRequested) event()  {}
