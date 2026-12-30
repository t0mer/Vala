package request

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/t0mer/vala/internal/arr"
	"github.com/t0mer/vala/internal/config"
	"github.com/t0mer/vala/internal/store"
)

// The operations approval can start.
const (
	OpAdd    = "add"
	OpSearch = "search"
	// OpSeasons fetches more seasons of a series that is already managed.
	OpSeasons = "seasons"
)

// The kinds of notice in the outbox.
const (
	// NoticeText sends a message.
	NoticeText = "text"
	// NoticeApproval sends the approver a card to decide on.
	NoticeApproval = "approval"
	// NoticeCard redraws the approver's card to match the request.
	NoticeCard = "card"
)

// Notice is the payload of an outbox row. The sender turns it into a message.
type Notice struct {
	Type      string            `json:"type"`
	RequestID int64             `json:"request,omitempty"`
	Key       string            `json:"key,omitempty"`
	Args      map[string]string `json:"args,omitempty"`
	Lang      string            `json:"lang,omitempty"`
	// Card shows the title's poster card with the text.
	Card bool `json:"card,omitempty"`
}

var (
	// ErrNoLabel means approval was pressed before a label was chosen.
	ErrNoLabel = errors.New("choose a label first")
	// ErrSetup means the settings do not fit the service.
	ErrSetup = errors.New("the settings do not fit the service")
)

const (
	draftTTL = 24 * time.Hour
	// keepClosed is how long closed requests are kept.
	keepClosed = 180 * 24 * time.Hour
)

// Service runs the life of requests.
type Service struct {
	cfg     *config.Config
	store   *store.Store
	catalog Catalog
	log     *slog.Logger

	// running holds the ids being added right now, so that recovery does not
	// touch them.
	running sync.Map
}

// NewService returns a Service.
func NewService(cfg *config.Config, st *store.Store, catalog Catalog, log *slog.Logger) *Service {
	return &Service{cfg: cfg, store: st, catalog: catalog, log: log}
}

// Catalog returns the lookup used by the service.
func (s *Service) Catalog() Catalog { return s.catalog }

// Store returns the database used by the service.
func (s *Service) Store() *store.Store { return s.store }

// MediaOf returns the title of a request.
func MediaOf(r store.Request) (Media, error) {
	var m Media
	if err := json.Unmarshal([]byte(r.Media), &m); err != nil {
		return m, fmt.Errorf("reading the title of request %d: %w", r.ID, err)
	}
	return m, nil
}

// Requester is who asks.
type Requester struct {
	ChatID    int64
	UserID    int64
	Name      string
	ChatTitle string
	// Text is what the person wrote.
	Text string
	Lang string
}

// Merged reports whether the requester is the approver in their private chat,
// so that one card serves both.
func (s *Service) Merged(r store.Request) bool {
	return r.RequesterChat == s.cfg.ApproverChatID
}

// Draft records a card that somebody may turn into a request.
func (s *Service) Draft(ctx context.Context, m Media, operation string, who Requester) (store.Request, error) {
	data, err := json.Marshal(m)
	if err != nil {
		return store.Request{}, err
	}
	r := store.Request{
		Kind: m.Kind, ExternalID: m.ExternalID(), Title: m.Title, Year: m.Year, Service: m.Service(),
		Operation: operation, Season: -1, State: Draft, RequesterChat: who.ChatID, RequesterUser: who.UserID,
		RequesterName: who.Name, ChatTitle: who.ChatTitle, OriginalText: who.Text, Lang: who.Lang, Media: string(data),
	}
	if m.Ref != nil {
		r.Instance, r.ItemID = m.Ref.Service, m.Ref.ID
	}
	return s.store.CreateRequest(ctx, r)
}

// move changes the state of a request. It fails with store.ErrState when the
// request cannot go there from where it is.
func (s *Service) move(ctx context.Context, id int64, to string, change func(*store.Request) store.Change) (store.Request, error) {
	var from []string
	for state := range transitions {
		if CanMove(state, to) {
			from = append(from, state)
		}
	}
	return s.moveFrom(ctx, id, from, to, change)
}

func (s *Service) moveFrom(ctx context.Context, id int64, from []string, to string, change func(*store.Request) store.Change) (store.Request, error) {
	for _, state := range from {
		if !CanMove(state, to) {
			return store.Request{}, fmt.Errorf("no change from %s to %s: %w", state, to, store.ErrState)
		}
	}
	return s.store.Update(ctx, id, from, func(r *store.Request) (store.Change, error) {
		r.State = to
		if closed(to) {
			r.ClosedAt = s.store.Now()
		}
		if change == nil {
			return store.Change{}, nil
		}
		return change(r), nil
	})
}

func (s *Service) notice(key string, chatID int64, n Notice) store.Notice {
	data, err := json.Marshal(n)
	if err != nil {
		// Notice holds only strings and numbers.
		panic(err)
	}
	return store.Notice{Key: key, ChatID: chatID, Payload: string(data)}
}

// text is a message to one chat about a request. event makes the key unique.
func (s *Service) text(r store.Request, event string, chatID int64, lang, key string, args map[string]string) store.Notice {
	if args == nil {
		args = map[string]string{}
	}
	args["title"] = titleWithYear(r)
	return s.notice(fmt.Sprintf("req:%d:%s:%d", r.ID, event, chatID), chatID,
		Notice{Type: NoticeText, RequestID: r.ID, Key: key, Args: args, Lang: lang})
}

func titleWithYear(r store.Request) string {
	if r.Year > 0 {
		return r.Title + " (" + strconv.Itoa(r.Year) + ")"
	}
	return r.Title
}

// card redraws the approver's card.
func (s *Service) card(r store.Request, event string) store.Notice {
	return s.notice(fmt.Sprintf("req:%d:card:%s", r.ID, event), s.cfg.ApproverChatID,
		Notice{Type: NoticeCard, RequestID: r.ID})
}

// approval sends the approver a new card.
func (s *Service) approval(r store.Request, event string) store.Notice {
	return s.notice(fmt.Sprintf("req:%d:approval:%s", r.ID, event), s.cfg.ApproverChatID,
		Notice{Type: NoticeApproval, RequestID: r.ID})
}

// audience returns the requester and every watcher.
func (s *Service) audience(ctx context.Context, r store.Request) ([]store.Watcher, error) {
	watchers, err := s.store.Watchers(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	return append([]store.Watcher{{ChatID: r.RequesterChat, Lang: r.Lang}}, watchers...), nil
}

// Submission is the outcome of asking for a title.
type Submission struct {
	Request store.Request
	// Watching means somebody else had already asked, and the chat will be
	// told when the title is ready.
	Watching bool
}

// Submit turns a draft into a request waiting for approval.
func (s *Service) Submit(ctx context.Context, id int64) (Submission, error) {
	draft, err := s.store.Request(ctx, id)
	if err != nil {
		return Submission{}, err
	}
	if draft.State != Draft {
		return Submission{}, store.ErrState
	}
	// A second try covers a request that closed between the two steps.
	for range 2 {
		active, err := s.store.ActiveFor(ctx, draft.Service, draft.ExternalID, draft.Scope, Active...)
		switch {
		case err == nil && active.ID == id:
			return Submission{}, store.ErrState
		case err == nil:
			if _, err := s.moveFrom(ctx, id, []string{Draft}, Cancelled, nil); err != nil {
				return Submission{}, err
			}
			if active.RequesterChat != draft.RequesterChat {
				if err := s.store.AddWatcher(ctx, active.ID, store.Watcher{ChatID: draft.RequesterChat, Lang: draft.Lang}); err != nil {
					return Submission{}, err
				}
			}
			return Submission{Request: active, Watching: true}, nil
		case !errors.Is(err, store.ErrNotFound):
			return Submission{}, err
		}
		r, err := s.moveFrom(ctx, id, []string{Draft}, AwaitingApproval, func(r *store.Request) store.Change {
			r.SubmittedAt = s.store.Now()
			return store.Change{
				Notices: []store.Notice{s.approval(*r, "0")},
				Events:  []store.Event{{UserID: r.RequesterUser, Name: "requested"}},
			}
		})
		if errors.Is(err, store.ErrDuplicate) {
			continue
		}
		return Submission{Request: r}, err
	}
	return Submission{}, store.ErrDuplicate
}

// Watch adds the chat to whatever request is active for the title. It reports
// false when there is none, or when it is the chat's own.
func (s *Service) Watch(ctx context.Context, m Media, w store.Watcher) (bool, error) {
	active, err := s.store.ActiveTitle(ctx, m.Service(), m.ExternalID(), Active...)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil || active.RequesterChat == w.ChatID {
		return false, err
	}
	return true, s.store.AddWatcher(ctx, active.ID, w)
}

// Cancel withdraws a request that nobody has approved.
func (s *Service) Cancel(ctx context.Context, id, userID int64) (store.Request, error) {
	before, err := s.store.Request(ctx, id)
	if err != nil {
		return before, err
	}
	audience, err := s.audience(ctx, before)
	if err != nil {
		return before, err
	}
	return s.move(ctx, id, Cancelled, func(r *store.Request) store.Change {
		change := store.Change{Events: []store.Event{{UserID: userID, Name: "cancelled"}}}
		if before.State == AwaitingApproval {
			change.Notices = append(change.Notices, s.card(*r, "cancelled"))
			for _, w := range audience[1:] {
				change.Notices = append(change.Notices, s.text(*r, "cancelled", w.ChatID, w.Lang, "request_cancelled", nil))
			}
		}
		return change
	})
}

// SetLabel records the approver's choice.
func (s *Service) SetLabel(ctx context.Context, id int64, label string) (store.Request, error) {
	return s.store.Update(ctx, id, []string{AwaitingApproval}, func(r *store.Request) (store.Change, error) {
		r.Label = label
		return store.Change{}, nil
	})
}

// SetStep records a step in the approver's dialogue.
func (s *Service) SetStep(ctx context.Context, id int64, step string) (store.Request, error) {
	return s.store.Update(ctx, id, []string{AwaitingApproval}, func(r *store.Request) (store.Change, error) {
		r.Step = step
		return store.Change{}, nil
	})
}

// Approve records the approver's yes and carries the request out. It is the
// only way a request reaches arr-mcp.
func (s *Service) Approve(ctx context.Context, id, userID int64) (store.Request, error) {
	if userID != s.cfg.ApproverChatID {
		return store.Request{}, errors.New("only the approver can approve")
	}
	r, err := s.store.Request(ctx, id)
	if err != nil {
		return r, err
	}
	if r.State != AwaitingApproval {
		return r, store.ErrState
	}
	instance := r.Instance
	if r.Operation == OpAdd {
		if r.Label == "" {
			return r, ErrNoLabel
		}
		target, err := s.Target(ctx, r.Kind, r.Label)
		if err != nil {
			return r, err
		}
		if len(target.Problems) > 0 {
			return r, fmt.Errorf("%w: %s", ErrSetup, target.Problems[0])
		}
		instance = target.Instance
	}
	if _, busy := s.running.LoadOrStore(id, true); busy {
		return r, store.ErrState
	}
	defer s.running.Delete(id)
	label := r.Label
	r, err = s.moveFrom(ctx, id, []string{AwaitingApproval}, Adding, func(r *store.Request) store.Change {
		r.ApprovedAt, r.Step, r.Instance = s.store.Now(), "", instance
		return store.Change{Events: []store.Event{{UserID: userID, Name: "approved", Detail: label}}}
	})
	if err != nil {
		return r, err
	}
	return s.execute(ctx, r)
}

// Retry carries out an approved request that failed.
func (s *Service) Retry(ctx context.Context, id, userID int64) (store.Request, error) {
	if userID != s.cfg.ApproverChatID {
		return store.Request{}, errors.New("only the approver can retry")
	}
	if _, busy := s.running.LoadOrStore(id, true); busy {
		return store.Request{}, store.ErrState
	}
	defer s.running.Delete(id)
	r, err := s.moveFrom(ctx, id, []string{Failed}, Adding, func(*store.Request) store.Change {
		return store.Change{Events: []store.Event{{UserID: userID, Name: "retried"}}}
	})
	if err != nil {
		return r, err
	}
	return s.execute(ctx, r)
}

// Decline records the approver's no.
func (s *Service) Decline(ctx context.Context, id, userID int64, reason string) (store.Request, error) {
	if userID != s.cfg.ApproverChatID {
		return store.Request{}, errors.New("only the approver can decline")
	}
	before, err := s.store.Request(ctx, id)
	if err != nil {
		return before, err
	}
	audience, err := s.audience(ctx, before)
	if err != nil {
		return before, err
	}
	return s.move(ctx, id, Declined, func(r *store.Request) store.Change {
		r.DeclineReason, r.Step = reason, ""
		change := store.Change{
			Notices: []store.Notice{s.card(*r, "declined")},
			Events:  []store.Event{{UserID: userID, Name: "declined"}},
		}
		for _, w := range audience {
			// The merged card already says it to the approver.
			if w.ChatID == s.cfg.ApproverChatID {
				continue
			}
			key := "declined"
			if reason != "" {
				key = "declined_reason"
			}
			change.Notices = append(change.Notices, s.text(*r, "declined", w.ChatID, w.Lang, key, map[string]string{"reason": reason}))
		}
		return change
	})
}

// execute does what was approved. The request is already in Adding, so that a
// crash at any point can be recognised.
func (s *Service) execute(ctx context.Context, r store.Request) (store.Request, error) {
	m, err := MediaOf(r)
	if err != nil {
		return s.fail(ctx, r, err)
	}

	if r.Operation == OpSeasons {
		return s.fetchSeasons(ctx, r)
	}
	if r.Operation == OpSearch {
		if _, err := s.catalog.Arr.TriggerSearch(ctx, arr.Ref{Service: r.Where(), ID: r.ItemID}, r.Season); err != nil {
			return s.fail(ctx, r, err)
		}
		return s.added(ctx, r, r.ItemID)
	}

	target, err := s.Target(ctx, r.Kind, r.Label)
	if err != nil {
		return s.fail(ctx, r, err)
	}
	if len(target.Problems) > 0 {
		return s.fail(ctx, r, fmt.Errorf("%w: %s", ErrSetup, target.Problems[0]))
	}
	// The label may have moved to another instance since the approval.
	if target.Instance != r.Where() {
		return s.fail(ctx, r, fmt.Errorf("%w: the label now belongs to %s", ErrSetup, target.Instance))
	}
	add := arr.Add{Service: r.Where(), ExternalID: r.ExternalID, QualityProfile: target.Profile, RootFolder: target.Root, Tag: r.Label}
	if r.Kind == arr.Series {
		add.Monitor = r.Scope
		if add.Monitor == "" {
			add.Monitor = "all"
		}
	}
	// arr-mcp refuses a second copy only within one instance.
	held, err := s.catalog.Instances(ctx, m)
	if err != nil {
		return s.fail(ctx, r, err)
	}
	if len(held) > 0 && !slices.ContainsFunc(held, func(ref arr.Ref) bool { return ref.Service == r.Where() }) {
		return s.fail(ctx, r, fmt.Errorf("%w: the title is already in %s", ErrSetup, held[0].Service))
	}
	res, err := s.catalog.Arr.AddMedia(ctx, add)
	if err != nil {
		// The answer may have been lost after the title was added.
		if errors.Is(err, arr.ErrUnavailable) {
			if ref, findErr := s.findItem(ctx, r, m); findErr == nil && ref != nil {
				return s.added(ctx, r, ref.ID)
			}
		}
		return s.fail(ctx, r, err)
	}
	if res.NoOp && r.Kind == arr.Series && r.Scope != ScopeFuture {
		return s.seasonsInstead(ctx, r, m)
	}
	itemID := ""
	if res.Result.ID > 0 {
		itemID = strconv.Itoa(res.Result.ID)
	} else {
		// A no-op means it is already there, and carries no id.
		ref, err := s.findItem(ctx, r, m)
		if err != nil {
			return s.fail(ctx, r, err)
		}
		if ref == nil {
			return s.fail(ctx, r, errors.New("the title is reported as existing but cannot be found"))
		}
		itemID = ref.ID
	}
	return s.added(ctx, r, itemID)
}

// refFor returns the title's item in the request's instance, or nil.
func refFor(r store.Request, m Media) *arr.Ref {
	for _, ref := range m.managed() {
		if ref.Service == r.Where() {
			return &ref
		}
	}
	return nil
}

// findItem returns the ref for the request's title in its instance, or nil when
// that instance does not have it.
func (s *Service) findItem(ctx context.Context, r store.Request, m Media) (*arr.Ref, error) {
	for _, year := range []int{m.Year, 0} {
		found, err := s.catalog.Find(ctx, Query{Title: m.Title, Year: year, Kind: r.Kind})
		if err != nil {
			return nil, err
		}
		for _, candidate := range found.All {
			if candidate.ExternalID() == r.ExternalID {
				return refFor(r, candidate), nil
			}
		}
	}
	return nil, errors.New("the title is no longer found by name")
}

func (s *Service) added(ctx context.Context, r store.Request, itemID string) (store.Request, error) {
	return s.moveFrom(ctx, r.ID, []string{Adding}, Searching, func(r *store.Request) store.Change {
		added := fmt.Sprintf("added:%d", r.Failures)
		// From here Failures counts failed downloads.
		r.ItemID, r.Step, r.LastError, r.Failures = itemID, "", "", 0
		change := store.Change{
			Notices: []store.Notice{s.card(*r, added)},
			Events:  []store.Event{{UserID: s.cfg.ApproverChatID, Name: "added"}},
		}
		if !s.Merged(*r) {
			change.Notices = append(change.Notices, s.text(*r, "approved", r.RequesterChat, r.Lang, "approved", nil))
		}
		return change
	})
}

func (s *Service) fail(ctx context.Context, r store.Request, cause error) (store.Request, error) {
	s.log.Warn("adding failed", "request", r.ID, "error", cause)
	message := cause.Error()
	var (
		toolErr *arr.ToolError
		half    *partialError
	)
	if errors.As(cause, &half) {
		message = half.text
	} else if errors.As(cause, &toolErr) {
		message = toolErr.Message
	} else if errors.Is(cause, arr.ErrUnavailable) {
		message = arr.ErrUnavailable.Error()
	}
	if len(message) > 500 {
		message = message[:500]
	}
	out, err := s.moveFrom(ctx, r.ID, []string{Adding}, Failed, func(r *store.Request) store.Change {
		r.Failures++
		r.LastError = message
		event := fmt.Sprintf("failed:%d", r.Failures)
		change := store.Change{Notices: []store.Notice{
			s.card(*r, event),
			s.text(*r, event, s.cfg.ApproverChatID, s.cfg.DefaultLanguage, "add_failed", map[string]string{"error": message}),
		}}
		if !s.Merged(*r) {
			change.Notices = append(change.Notices, s.text(*r, "delayed", r.RequesterChat, r.Lang, "add_delayed", nil))
		}
		return change
	})
	if err != nil {
		return out, err
	}
	return out, cause
}

// Recover looks at requests left in Adding by a crash. A title that was added
// goes on to be followed; otherwise the approver is asked again. Nothing is
// ever added here.
func (s *Service) Recover(ctx context.Context) error {
	stuck, err := s.store.InStates(ctx, Adding)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range stuck {
		if _, busy := s.running.Load(r.ID); busy {
			continue
		}
		errs = append(errs, s.recoverOne(ctx, r))
	}
	return errors.Join(errs...)
}

func (s *Service) recoverOne(ctx context.Context, r store.Request) error {
	m, err := MediaOf(r)
	if err != nil {
		return err
	}
	// Some of the seasons may have been asked for. Retry carries on.
	if r.Operation == OpSeasons && r.Step != "" {
		_, err := s.fail(ctx, r, errors.New("interrupted by a restart"))
		if s.stillAdding(ctx, r.ID) {
			return err
		}
		return nil
	}
	if r.Operation == OpAdd {
		found, err := s.catalog.Find(ctx, Query{Title: m.Title, Year: m.Year, Kind: r.Kind})
		if err != nil {
			return err
		}
		for _, candidate := range found.All {
			if candidate.ExternalID() != r.ExternalID {
				continue
			}
			if ref := refFor(r, candidate); ref != nil {
				_, err := s.added(ctx, r, ref.ID)
				return err
			}
		}
	}
	_, err = s.moveFrom(ctx, r.ID, []string{Adding}, AwaitingApproval, func(r *store.Request) store.Change {
		r.Failures++
		r.SubmittedAt, r.ApprovedAt, r.ApproverMsg = s.store.Now(), time.Time{}, 0
		event := fmt.Sprintf("restart:%d", r.Failures)
		return store.Change{Notices: []store.Notice{
			s.text(*r, event, s.cfg.ApproverChatID, s.cfg.DefaultLanguage, "approve_again", nil),
			s.approval(*r, event),
		}}
	})
	return err
}

func (s *Service) stillAdding(ctx context.Context, id int64) bool {
	r, err := s.store.Request(ctx, id)
	return err != nil || r.State == Adding
}

// Expire closes requests nobody answered and drafts nobody used, and deletes
// what is old.
func (s *Service) Expire(ctx context.Context) error {
	open, err := s.store.InStates(ctx, Draft, AwaitingApproval, Failed)
	if err != nil {
		return err
	}
	now := s.store.Now()
	var errs []error
	for _, r := range open {
		switch {
		case r.State == Draft && now.Sub(r.CreatedAt) > draftTTL:
			_, err = s.moveFrom(ctx, r.ID, []string{Draft}, Expired, nil)
		case r.State == AwaitingApproval && now.Sub(r.SubmittedAt) > s.cfg.RequestExpiry:
			var audience []store.Watcher
			if audience, err = s.audience(ctx, r); err != nil {
				break
			}
			_, err = s.moveFrom(ctx, r.ID, []string{AwaitingApproval}, Expired, func(r *store.Request) store.Change {
				change := store.Change{Notices: []store.Notice{s.card(*r, "expired")}}
				for _, w := range audience {
					change.Notices = append(change.Notices, s.text(*r, "expired", w.ChatID, w.Lang, "request_expired", nil))
				}
				return change
			})
		case r.State == Failed && now.Sub(r.ApprovedAt) > s.cfg.RequestExpiry:
			var audience []store.Watcher
			if audience, err = s.audience(ctx, r); err != nil {
				break
			}
			_, err = s.moveFrom(ctx, r.ID, []string{Failed}, Expired, func(r *store.Request) store.Change {
				change := store.Change{Notices: []store.Notice{s.card(*r, "expired")}}
				for _, w := range audience {
					change.Notices = append(change.Notices, s.text(*r, "expired", w.ChatID, w.Lang, "request_expired", nil))
				}
				return change
			})
		default:
			continue
		}
		if err != nil && !errors.Is(err, store.ErrState) {
			errs = append(errs, err)
		}
	}
	errs = append(errs, s.store.Cleanup(ctx, keepClosed))
	return errors.Join(errs...)
}
