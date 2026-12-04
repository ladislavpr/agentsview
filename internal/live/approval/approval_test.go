package approval

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testQuestion = Question{
	SessionID:    "aaaaaaaa-0000-4000-8000-000000000001",
	Title:        "Fix the login form",
	Folder:       "/work/alpha",
	LastActivity: time.Date(2026, 12, 4, 9, 30, 0, 0, time.FixedZone("CET", 3600)),
}

// asked is the outcome of one Ask.
type asked struct {
	answer Answer
	err    error
}

// ask runs Ask in its own goroutine.
func ask(ctx context.Context, b *Broker, q Question) <-chan asked {
	done := make(chan asked, 1)
	go func() {
		a, err := b.Ask(ctx, q)
		done <- asked{a, err}
	}()
	return done
}

func TestAskWithoutAWindowRefusesAtOnce(t *testing.T) {
	b := NewBroker()
	_, err := b.Ask(t.Context(), testQuestion)
	require.ErrorIs(t, err, ErrNoApprover)
	assert.Empty(t, b.List())
}

func TestAnswers(t *testing.T) {
	tests := []struct {
		name   string
		answer Answer
	}{
		{"allow", Answer{Allow: true}},
		{"allow, don't ask again", Answer{Allow: true, DontAskAgain: true}},
		{"deny", Answer{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := NewBroker()
				window := b.Subscribe(t.Context())
				assert.Empty(t, <-window, "a new window learns there is no question")

				done := ask(t.Context(), b, testQuestion)
				list := <-window
				require.Len(t, list, 1)
				p := list[0]
				assert.Equal(t, testQuestion.SessionID, p.SessionID)
				assert.Equal(t, "aaaaaaaa", p.ShortID)
				assert.Equal(t, "Fix the login form", p.Title)
				assert.Equal(t, "/work/alpha", p.Folder)
				assert.Equal(t, "alpha", p.Project)
				assert.Equal(t, time.Date(2026, 12, 4, 8, 30, 0, 0, time.UTC), p.LastActivity)
				assert.True(t, b.Waiting(p.ID))
				assert.Equal(t, time.Now().Add(time.Minute).UTC(), p.ExpiresAt)
				assert.NotEmpty(t, p.ID)

				require.NoError(t, b.Answer(p.ID, tt.answer))
				got := <-done
				require.NoError(t, got.err)
				assert.Equal(t, tt.answer, got.answer)
				assert.Empty(t, <-window, "the window learns the question is gone")
				assert.False(t, b.Waiting(p.ID))
				assert.ErrorIs(t, b.Answer(p.ID, Answer{Allow: true}), ErrNotPending, "a question is answered once")
			})
		})
	}
}

func TestQuestionExpiresAfterAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := NewBroker()
		window := b.Subscribe(t.Context())
		<-window
		start := time.Now()
		done := ask(t.Context(), b, testQuestion)
		p := (<-window)[0]

		got := <-done
		require.ErrorIs(t, got.err, ErrExpired)
		assert.Equal(t, time.Minute, time.Since(start))
		assert.Empty(t, <-window)
		assert.ErrorIs(t, b.Answer(p.ID, Answer{Allow: true}), ErrNotPending, "an expired question takes no answer")
	})
}

func TestGivingUpWithdrawsTheQuestion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := NewBroker()
		window := b.Subscribe(t.Context())
		<-window
		ctx, cancel := context.WithCancel(t.Context())
		done := ask(ctx, b, testQuestion)
		p := (<-window)[0]

		cancel()
		got := <-done
		require.ErrorIs(t, got.err, context.Canceled)
		assert.Empty(t, <-window)
		assert.ErrorIs(t, b.Answer(p.ID, Answer{Allow: true}), ErrNotPending)
	})
}

func TestOneQuestionAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := NewBroker()
		window := b.Subscribe(t.Context())
		<-window
		done := ask(t.Context(), b, testQuestion)
		p := (<-window)[0]

		_, err := b.Ask(t.Context(), Question{SessionID: "bbbbbbbb-0000-4000-8000-000000000002", Folder: "/work/beta"})
		require.ErrorIs(t, err, ErrBusy)
		assert.Len(t, b.List(), 1)

		require.NoError(t, b.Answer(p.ID, Answer{}))
		<-done
	})
}

func TestClosedWindowsCannotAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := NewBroker()
		ctx, closeWindow := context.WithCancel(t.Context())
		window := b.Subscribe(ctx)
		<-window
		closeWindow()
		_, open := <-window
		assert.False(t, open, "the subscription ends with its window")

		_, err := b.Ask(t.Context(), testQuestion)
		assert.ErrorIs(t, err, ErrNoApprover)
	})
}

func TestGate(t *testing.T) {
	const a, other = "aaaaaaaa-0000-4000-8000-000000000001", "bbbbbbbb-0000-4000-8000-000000000002"
	t.Run("one resume every 5 seconds", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := NewGate()
			require.NoError(t, g.Begin(a))
			time.Sleep(4 * time.Second)
			assert.ErrorIs(t, g.Begin(other), ErrTooSoon)
			time.Sleep(time.Second)
			assert.NoError(t, g.Begin(other))
		})
	})
	t.Run("the interval counts from the answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := NewGate()
			require.NoError(t, g.Begin(a))
			time.Sleep(30 * time.Second)
			g.Answered(a, Allowed)
			time.Sleep(4 * time.Second)
			assert.ErrorIs(t, g.Begin(other), ErrTooSoon)
			time.Sleep(time.Second)
			assert.NoError(t, g.Begin(a), "allowed sessions are not held back")
		})
	})
	t.Run("a declined session waits 10 minutes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := NewGate()
			require.NoError(t, g.Begin(a))
			g.Answered(a, Declined)
			time.Sleep(time.Minute)
			assert.ErrorIs(t, g.Begin(a), ErrDeclined)
			assert.NoError(t, g.Begin(other), "other sessions may be asked about after the backoff")
			g.Answered(other, Allowed)
			time.Sleep(9 * time.Minute)
			assert.NoError(t, g.Begin(a))
		})
	})
	t.Run("after a decline every session waits, longer with each decline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := NewGate()
			sessions := []string{
				"cccccccc-0000-4000-8000-000000000003", "dddddddd-0000-4000-8000-000000000004",
				"eeeeeeee-0000-4000-8000-000000000005", "ffffffff-0000-4000-8000-000000000006",
			}
			// Each decline in a row doubles the wait: 1, 2, 4, 8 minutes.
			for i, wait := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute} {
				g.Answered(sessions[i], Declined)
				time.Sleep(wait - time.Second)
				err := g.Begin(other)
				require.ErrorIs(t, err, ErrBackingOff, "round %d", i)
				assert.Contains(t, err.Error(), "try again in 1s")
				time.Sleep(time.Second)
			}
			assert.NoError(t, g.Begin(other))
		})
	})
	t.Run("the backoff stops doubling at 30 minutes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := NewGate()
			for range 7 {
				g.Answered(a, Declined)
			}
			time.Sleep(30*time.Minute - time.Second)
			assert.ErrorIs(t, g.Begin(other), ErrBackingOff)
			time.Sleep(time.Second)
			assert.NoError(t, g.Begin(other))
		})
	})
	t.Run("an allow ends the backoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := NewGate()
			g.Answered(a, Declined)
			g.Answered(a, Declined)
			time.Sleep(time.Minute)
			assert.ErrorIs(t, g.Begin(other), ErrBackingOff, "two declines: two minutes")
			g.Answered(other, Allowed)
			time.Sleep(ResumeInterval)
			require.NoError(t, g.Begin(other))
			g.Answered(other, Declined)
			time.Sleep(time.Minute)
			assert.NoError(t, g.Begin("cccccccc-0000-4000-8000-000000000003"), "after an allow, a decline waits one minute again")
		})
	})
	t.Run("a question nobody answered starts no backoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := NewGate()
			require.NoError(t, g.Begin(a))
			g.Answered(a, Unanswered)
			time.Sleep(ResumeInterval)
			assert.NoError(t, g.Begin(a))
		})
	})
	t.Run("3 resumes per 10 minutes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := NewGate()
			for range 3 {
				require.NoError(t, g.Begin(a))
				g.Answered(a, Allowed)
				time.Sleep(time.Minute)
			}
			err := g.Begin(other)
			require.ErrorIs(t, err, ErrTooMany)
			assert.Contains(t, err.Error(), "try again in 7m0s")
			time.Sleep(7*time.Minute - time.Second)
			assert.ErrorIs(t, g.Begin(other), ErrTooMany)
			time.Sleep(time.Second)
			assert.NoError(t, g.Begin(other), "the first resume left the window")
			assert.ErrorIs(t, g.Begin(other), ErrTooSoon)
		})
	})
}
