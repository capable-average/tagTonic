package fetcher

// MetadataOutcome represents the explicit result of processing a single metadata
// type (lyrics or artwork) for a file.
type MetadataOutcome int

const (
	OutcomeNotRequested MetadataOutcome = iota
	OutcomeAlreadyPresent
	OutcomeUpdated
	OutcomeUnavailable
	OutcomeFetchFailed
	OutcomeWriteFailed
)

func (o MetadataOutcome) String() string {
	switch o {
	case OutcomeNotRequested:
		return "not_requested"
	case OutcomeAlreadyPresent:
		return "already_present"
	case OutcomeUpdated:
		return "updated"
	case OutcomeUnavailable:
		return "unavailable"
	case OutcomeFetchFailed:
		return "fetch_failed"
	case OutcomeWriteFailed:
		return "write_failed"
	default:
		return "unknown"
	}
}

func (o MetadataOutcome) IsFailure() bool {
	return o == OutcomeFetchFailed || o == OutcomeWriteFailed
}
