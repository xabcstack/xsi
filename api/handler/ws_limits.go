package handler

import (
	"context"
	"errors"
	"time"

	"xsi/conf"

	"github.com/gorilla/websocket"
	"golang.org/x/sync/semaphore"
)

// Gorilla's read limit counts wire bytes. Limit the decompressed reader too.
func readWSMessage(conn *websocket.Conn, limit int64) (int, []byte, error) {
	kind, reader, err := conn.NextReader()
	if err != nil {
		return kind, nil, err
	}
	payload, err := readBoundedRequestBody(reader, limit, 0)
	if errors.Is(err, errRequestBodyTooLarge) {
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseMessageTooBig, "message too large"),
			time.Now().Add(wsWriteTimeout))
		return kind, nil, websocket.ErrReadLimit
	}
	return kind, payload, err
}

const wsRelayQueueFrames = 128

var wsRelayQueueBytes = conf.GetEnvInt64("WS_RELAY_QUEUE_BYTES", 32<<20, wsMaxMessageBytes)

// wsFrameQueue carries upstream frames to the client writer, bounded in both
// frames and bytes: a slow client holds back the upstream reader only once the
// queue is full.
type wsFrameQueue struct {
	frames chan wsFrame
	bytes  *semaphore.Weighted
}

func newWSFrameQueue() *wsFrameQueue {
	return &wsFrameQueue{
		frames: make(chan wsFrame, wsRelayQueueFrames),
		bytes:  semaphore.NewWeighted(wsRelayQueueBytes),
	}
}

func (q *wsFrameQueue) send(ctx context.Context, frame wsFrame) error {
	size := int64(len(frame.Payload))
	if err := q.bytes.Acquire(ctx, size); err != nil {
		return err
	}
	select {
	case q.frames <- frame:
		return nil
	case <-ctx.Done():
		q.bytes.Release(size)
		return ctx.Err()
	}
}
