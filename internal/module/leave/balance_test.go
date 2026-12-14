package leave

import (
	"errors"
	"testing"
)

func TestBalanceTransitions(t *testing.T) {
	t.Parallel()
	b := Balance{Entitlement: 12}

	r, err := b.Reserve(3)
	if err != nil || r.Pending != 3 || r.Used != 0 || r.Remaining() != 9 {
		t.Fatalf("reserve = %+v, %v", r, err)
	}
	if b.Pending != 0 {
		t.Fatal("transitions must not mutate the receiver")
	}
	c, err := r.Commit(3)
	if err != nil || c.Pending != 0 || c.Used != 3 || c.Remaining() != 9 {
		t.Fatalf("commit = %+v, %v", c, err)
	}
	rel, err := r.Release(3)
	if err != nil || rel.Pending != 0 || rel.Used != 0 || rel.Remaining() != 12 {
		t.Fatalf("release = %+v, %v", rel, err)
	}
	rest, err := c.Restore(3)
	if err != nil || rest.Used != 0 || rest.Remaining() != 12 {
		t.Fatalf("restore = %+v, %v", rest, err)
	}
}

func TestBalanceGuards(t *testing.T) {
	t.Parallel()
	b := Balance{Entitlement: 2, Used: 1, Pending: 0.5}
	if _, err := b.Reserve(1); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("reserve above remaining = %v", err)
	}
	if _, err := b.Reserve(0.5); err != nil {
		t.Fatalf("reserving exactly the remaining half day must work: %v", err)
	}
	if _, err := b.Commit(1); !errors.Is(err, ErrBalanceDrift) {
		t.Fatalf("commit above pending = %v", err)
	}
	if _, err := b.Release(1); !errors.Is(err, ErrBalanceDrift) {
		t.Fatalf("release above pending = %v", err)
	}
	if _, err := b.Restore(2); !errors.Is(err, ErrBalanceDrift) {
		t.Fatalf("restore above used = %v", err)
	}
}

func TestBalanceHalfDaySums(t *testing.T) {
	t.Parallel()
	b := Balance{Entitlement: 1}
	var err error
	for i := 0; i < 2; i++ {
		if b, err = b.Reserve(0.5); err != nil {
			t.Fatal(err)
		}
	}
	if b.Remaining() != 0 {
		t.Fatalf("remaining = %v", b.Remaining())
	}
	if _, err := b.Reserve(0.5); !errors.Is(err, ErrInsufficientBalance) {
		t.Fatalf("third half day = %v", err)
	}
}
