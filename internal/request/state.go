package request

import "slices"

// The states of a request.
const (
	Draft            = "draft"
	AwaitingApproval = "awaiting_approval"
	Adding           = "adding"
	Searching        = "searching"
	Fetching         = "downloading"
	NotFound         = "not_found"
	Stuck            = "stuck"
	Ready            = "ready"
	Declined         = "declined"
	Expired          = "expired"
	Cancelled        = "cancelled"
	Failed           = "failed"
)

// transitions lists every change of state there is.
var transitions = map[string][]string{
	Draft:            {AwaitingApproval, Cancelled, Expired},
	AwaitingApproval: {Adding, Declined, Expired, Cancelled},
	// Adding returns to AwaitingApproval when a restart finds nothing was added.
	Adding:    {Searching, Failed, AwaitingApproval},
	Failed:    {Adding, Declined, Expired},
	Searching: {Fetching, Ready, NotFound, Stuck, Expired},
	Fetching:  {Searching, Ready, Stuck, Expired},
	NotFound:  {Fetching, Ready, Stuck, Expired},
	Stuck:     {Searching, Fetching, Ready, Expired},
}

// The scopes of a series request: what is monitored when it is added.
const (
	ScopeAll    = "all"
	ScopeLatest = "lastSeason"
	ScopeFuture = "future"
)

// Followed are the states in which downloads are followed.
var Followed = []string{Searching, Fetching, NotFound, Stuck}

// Active are the states that block a second request for the same title. The
// same list is in the unique index of the database.
var Active = []string{AwaitingApproval, Adding, Searching, Fetching, NotFound, Stuck, Failed}

// CanMove reports whether a request may go from one state to another.
func CanMove(from, to string) bool { return slices.Contains(transitions[from], to) }

// closed reports whether nothing more will happen to the request.
func closed(state string) bool {
	return state == Ready || state == Declined || state == Expired || state == Cancelled
}
