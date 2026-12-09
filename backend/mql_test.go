package main

import (
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func TestParseMQLFindCommand(t *testing.T) {
	query, err := parseMQLCommand(`
		db.events.find({ status: 'active', score: { $gte: 80 } }, { name: 1, nested: 1 })
			.sort({ index: 1 })
			.skip(10)
			.limit(25)
			.toArray()
	`)
	if err != nil {
		t.Fatalf("parseMQLCommand() error = %v", err)
	}
	if query.mode != "find" {
		t.Fatalf("mode = %q, want find", query.mode)
	}
	if query.collection != "events" {
		t.Fatalf("collection = %q, want events", query.collection)
	}
	if query.filter["status"] != "active" {
		t.Fatalf("filter status = %#v", query.filter["status"])
	}
	if query.projection["name"] != int64(1) {
		t.Fatalf("projection = %#v", query.projection)
	}
	if query.sort["index"] != int64(1) {
		t.Fatalf("sort = %#v", query.sort)
	}
	if query.baseSkip != 10 || query.limit != 25 {
		t.Fatalf("skip/limit = %d/%d, want 10/25", query.baseSkip, query.limit)
	}
}

func TestParseMQLGetCollectionAndBSONLiterals(t *testing.T) {
	query, err := parseMQLCommand(`db.getCollection('events').find({
		_id: ObjectId('507f1f77bcf86cd799439011'),
		createdAt: { $gte: ISODate('2026-12-01T00:00:00Z') },
		sequence: NumberLong('9007199254740993')
	})`)
	if err != nil {
		t.Fatalf("parseMQLCommand() error = %v", err)
	}
	id, ok := query.filter["_id"].(primitive.ObjectID)
	if !ok || id.Hex() != "507f1f77bcf86cd799439011" {
		t.Fatalf("_id = %#v", query.filter["_id"])
	}
	created, ok := query.filter["createdAt"].(bson.M)
	if !ok {
		t.Fatalf("createdAt = %#v, want document", query.filter["createdAt"])
	}
	if _, ok := created["$gte"].(primitive.DateTime); !ok {
		t.Fatalf("createdAt.$gte = %#v, want DateTime", created["$gte"])
	}
	if query.filter["sequence"] != int64(9007199254740993) {
		t.Fatalf("sequence = %#v", query.filter["sequence"])
	}
}

func TestParseMQLAggregateCommand(t *testing.T) {
	query, err := parseMQLCommand(`db.events.aggregate([
		{ $match: { status: 'active' } },
		{ $group: { _id: '$status', count: { $sum: 1 } } },
		{ $limit: 20 }
	]).toArray()`)
	if err != nil {
		t.Fatalf("parseMQLCommand() error = %v", err)
	}
	if query.mode != "aggregate" {
		t.Fatalf("mode = %q, want aggregate", query.mode)
	}
	if len(query.pipeline) != 3 {
		t.Fatalf("pipeline length = %d, want 3", len(query.pipeline))
	}
	if query.limit != 20 {
		t.Fatalf("limit = %d, want 20", query.limit)
	}
}

func TestParseMQLRejectsUnsafeOrUnsupportedSyntax(t *testing.T) {
	for _, command := range []string{
		`db.events.updateOne({}, { $set: { active: true } })`,
		`db.events.find({}).forEach(fn => print(fn))`,
		`db.events.aggregate([{ $out: 'archive' }])`,
		`process.exit(0)`,
		`db.events.find({ status: unknownValue })`,
	} {
		if _, err := parseMQLCommand(command); err == nil {
			t.Fatalf("parseMQLCommand(%s) expected an error", command)
		}
	}
}

func TestParseMQLExtendedJSON(t *testing.T) {
	query, err := parseMQLCommand(`find({
		_id: { $oid: "507f1f77bcf86cd799439011" },
		createdAt: { $date: "2026-12-01T00:00:00Z" }
	})`)
	if err != nil {
		t.Fatalf("parseMQLCommand() error = %v", err)
	}
	if _, ok := query.filter["_id"].(primitive.ObjectID); !ok {
		t.Fatalf("_id = %#v, want ObjectID", query.filter["_id"])
	}
	if _, ok := query.filter["createdAt"].(primitive.DateTime); !ok {
		t.Fatalf("createdAt = %#v, want DateTime", query.filter["createdAt"])
	}
}
