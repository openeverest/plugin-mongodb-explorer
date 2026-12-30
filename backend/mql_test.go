package main

import (
	"reflect"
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
	if lookupField(query.filter, "status") != "active" {
		t.Fatalf("filter status = %#v", lookupField(query.filter, "status"))
	}
	if lookupField(query.projection, "name") != int64(1) {
		t.Fatalf("projection = %#v", query.projection)
	}
	if lookupField(query.sort, "index") != int64(1) {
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
	id, ok := lookupField(query.filter, "_id").(primitive.ObjectID)
	if !ok || id.Hex() != "507f1f77bcf86cd799439011" {
		t.Fatalf("_id = %#v", lookupField(query.filter, "_id"))
	}
	since := lookupField(lookupField(query.filter, "createdAt"), "$gte")
	if _, ok := since.(primitive.DateTime); !ok {
		t.Fatalf("createdAt.$gte = %#v, want DateTime", since)
	}
	if lookupField(query.filter, "sequence") != int64(9007199254740993) {
		t.Fatalf("sequence = %#v", lookupField(query.filter, "sequence"))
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
	if _, ok := lookupField(query.filter, "_id").(primitive.ObjectID); !ok {
		t.Fatalf("_id = %#v, want ObjectID", lookupField(query.filter, "_id"))
	}
	if _, ok := lookupField(query.filter, "createdAt").(primitive.DateTime); !ok {
		t.Fatalf("createdAt = %#v, want DateTime", lookupField(query.filter, "createdAt"))
	}
}

func TestParseMQLValues(t *testing.T) {
	newYear := primitive.DateTime(1767225600000)
	for source, want := range map[string]any{
		`ISODate("2026-01-01")`:                               newYear,
		`ISODate("2026-01-01T00:00")`:                         newYear,
		`ISODate("2026-01-01T00:00:00")`:                      newYear,
		`ISODate("2026-01-01T02:00:00+02:00")`:                newYear,
		`{$date: {$numberLong: "-1000"}}`:                     primitive.DateTime(-1000),
		`{$timestamp: {t: 5, i: 1}}`:                          primitive.Timestamp{T: 5, I: 1},
		`{$minKey: 1}`:                                        primitive.MinKey{},
		`{$regularExpression: {pattern: "^a", options: "i"}}`: primitive.Regex{Pattern: "^a", Options: "i"},
		`{a: 1, b: 2, a: 3}`:                                  bson.D{{Key: "a", Value: int64(3)}, {Key: "b", Value: int64(2)}},
	} {
		query, err := parseMQLCommand(`find({v: ` + source + `})`)
		if err != nil {
			t.Errorf("%s: %v", source, err)
			continue
		}
		if got := query.filter[0].Value; !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %#v, want %#v", source, got, want)
		}
	}
	if _, err := parseMQLCommand(`find({v: ISODate("yesterday")})`); err == nil {
		t.Error("an invalid date was accepted")
	}
}
