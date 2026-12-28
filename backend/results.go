package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// Documents are held in memory while they're encoded, so their total size and
// the number of requests doing it at once are limited.
const (
	maxResultBytes       = 8 << 20
	maxConcurrentResults = 2
	// MongoDB fills a batch with up to 16 MB, also for requests still waiting
	// for their turn. One document at a time costs a round trip each.
	resultBatchSize = 1
)

var resultSlots = make(chan struct{}, maxConcurrentResults)

func acquireResultSlot(ctx context.Context) (release func(), err error) {
	select {
	case resultSlots <- struct{}{}:
		return func() { <-resultSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// readDocuments passes at most limit documents to add and reports whether there
// are more. A single document may exceed maxResultBytes, or it could never be read.
func readDocuments(ctx context.Context, cursor *mongo.Cursor, limit int, add func(bson.Raw) error) (more bool, err error) {
	size := 0
	for count := 0; cursor.Next(ctx); count++ {
		if count == limit {
			return true, nil
		}
		size += len(cursor.Current)
		if size > maxResultBytes && count > 0 {
			return false, &requestError{http.StatusRequestEntityTooLarge, fmt.Sprintf(
				"the documents on this page exceed %d MB; use a smaller page or a projection", maxResultBytes>>20)}
		}
		if err := add(cursor.Current); err != nil {
			return false, err
		}
	}
	return false, cursor.Err()
}

func encodeExtJSON(raw bson.Raw) (json.RawMessage, error) {
	var document bson.D
	if err := bson.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("decode document: %w", err)
	}
	encoded, err := bson.MarshalExtJSON(exactIntegers(document), false, false)
	if err != nil {
		return nil, fmt.Errorf("encode document as Extended JSON: %w", err)
	}
	return encoded, nil
}
