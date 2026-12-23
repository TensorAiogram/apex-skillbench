package orchestrator

// transactionFaultHook is a test-only crash-injection point. Tests may set it
// to return an error at a named persistence boundary. Production code leaves it
// nil.
var transactionFaultHook func(point string) error

func runTransactionFault(point string) error {
	if transactionFaultHook != nil {
		return transactionFaultHook(point)
	}
	return nil
}
