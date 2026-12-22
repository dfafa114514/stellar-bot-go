package bot

import (
	"context"
	"net"
	"testing"
	"time"

	mcnet "github.com/Tnze/go-mc/net"
	pk "github.com/Tnze/go-mc/net/packet"
	"github.com/Tnze/go-mc/net/queue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestConn_PendingWrites_TracksBacklogAndDrainsToZero guards the
// instrumentation added chasing a live "kicked for floating too long"
// incident (mc-agent, 2026-11-24): PendingWrites must reflect how many
// packets are queued ahead of the underlying network write actually
// completing, so a caller sending at a fixed cadence regardless of
// network conditions (PhysicsMovementExecutor, at 20 TPS) can detect a
// building backlog instead of unconditionally queueing on top of it.
//
// net.Pipe's Write blocks until a matching Read happens on the other
// end, which this test uses to deterministically hold the connection's
// in-flight write open while asserting the backlog of still-queued
// packets behind it, then drains everything and asserts it returns to
// zero - rather than relying on real network timing, which would be
// flaky.
func TestConn_PendingWrites_TracksBacklogAndDrainsToZero(t *testing.T) {
	serverSide, clientSide := net.Pipe()
	defer serverSide.Close()
	defer clientSide.Close()

	mcConn := mcnet.WrapConn(clientSide)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	qr := queue.NewLinkedQueue[pk.Packet]()
	qw := queue.NewLinkedQueue[pk.Packet]()
	wrapped := wrapConn(ctx, mcConn, qr, qw, nil, nil, nil, "pending-writes-test-bot", nil)

	assert.Equal(t, int64(0), wrapped.PendingWrites(), "no writes queued yet")

	const totalPackets = 5
	for i := 0; i < totalPackets; i++ {
		require.NoError(t, wrapped.WritePacket(pk.Marshal(int32(0), pk.Byte(i))))
	}

	// WriteLoop pulls (and so decrements PendingWrites for) exactly one
	// of these before net.Pipe's synchronous Write blocks it, waiting
	// for a Read on serverSide - leaving the other totalPackets-1 still
	// counted as pending. Poll rather than sleep a fixed duration: the
	// goroutine scheduling that gets WriteLoop to that blocking Write is
	// not itself deterministic in timing, only in eventual outcome.
	require.Eventually(t, func() bool {
		return wrapped.PendingWrites() == int64(totalPackets-1)
	}, time.Second, time.Millisecond, "backlog must settle at totalPackets-1 once WriteLoop blocks on the in-flight write")

	// Drain every packet from the server side, unblocking WriteLoop's
	// writes one at a time.
	buf := make([]byte, 256)
	for i := 0; i < totalPackets; i++ {
		_, err := serverSide.Read(buf)
		require.NoError(t, err)
	}

	require.Eventually(t, func() bool {
		return wrapped.PendingWrites() == int64(0)
	}, time.Second, time.Millisecond, "backlog must drain to zero once every write completes")
}
