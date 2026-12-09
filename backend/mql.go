package main

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type mqlParser struct {
	source string
	pos    int
}

func parseMQLCommand(source string) (*parsedWorkbenchQuery, error) {
	parser := &mqlParser{source: strings.TrimSpace(source)}
	if parser.source == "" {
		return nil, fmt.Errorf("enter a MongoDB find or aggregate command")
	}

	collection, err := parser.parseCollectionPrefix()
	if err != nil {
		return nil, err
	}
	method, err := parser.readIdentifier()
	if err != nil {
		return nil, fmt.Errorf("expected a find or aggregate command: %w", err)
	}
	args, err := parser.parseCallArguments()
	if err != nil {
		return nil, fmt.Errorf("%s arguments: %w", method, err)
	}

	parsed := &parsedWorkbenchQuery{
		collection: collection,
		limit:      maxQueryLimit,
		filter:     bson.M{},
	}

	switch method {
	case "find":
		parsed.mode = "find"
		if len(args) > 2 {
			return nil, fmt.Errorf("find accepts at most a filter and projection")
		}
		if len(args) > 0 {
			filter, err := mqlDocument(args[0], "find filter")
			if err != nil {
				return nil, err
			}
			parsed.filter = filter
		}
		if len(args) > 1 {
			projection, err := mqlDocument(args[1], "find projection")
			if err != nil {
				return nil, err
			}
			parsed.projection = projection
		}
	case "aggregate":
		parsed.mode = "aggregate"
		if len(args) != 1 {
			return nil, fmt.Errorf("aggregate requires one pipeline array")
		}
		stages, ok := args[0].(bson.A)
		if !ok {
			return nil, fmt.Errorf("aggregate pipeline must be an array")
		}
		parsed.pipeline = make(mongo.Pipeline, 0, len(stages))
		parsed.limit = maxQueryLimit
		for index, value := range stages {
			stage, err := mqlDocument(value, fmt.Sprintf("pipeline stage %d", index+1))
			if err != nil {
				return nil, err
			}
			if len(stage) != 1 {
				return nil, fmt.Errorf("pipeline stage %d must contain exactly one operator", index+1)
			}
			if _, exists := stage["$out"]; exists {
				return nil, fmt.Errorf("pipeline stage $out is disabled in the read-only workbench")
			}
			if _, exists := stage["$merge"]; exists {
				return nil, fmt.Errorf("pipeline stage $merge is disabled in the read-only workbench")
			}
			if value, exists := stage["$limit"]; exists {
				limit, err := mqlPositiveInteger(value, "$limit")
				if err != nil {
					return nil, err
				}
				parsed.limit = min(parsed.limit, limit)
			}
			parsed.pipeline = append(parsed.pipeline, bson.D{{Key: stageKey(stage), Value: stage[stageKey(stage)]}})
		}
	default:
		return nil, fmt.Errorf("unsupported command %q; use find or aggregate", method)
	}

	for {
		parser.skipSpace()
		if parser.done() || parser.consume(';') {
			parser.skipSpace()
			if !parser.done() {
				return nil, parser.errorf("unexpected text after the MongoDB command")
			}
			return parsed, nil
		}
		if !parser.consume('.') {
			return nil, parser.errorf("expected a chained method or end of command")
		}
		chain, err := parser.readIdentifier()
		if err != nil {
			return nil, err
		}
		chainArgs, err := parser.parseCallArguments()
		if err != nil {
			return nil, fmt.Errorf("%s arguments: %w", chain, err)
		}
		switch chain {
		case "toArray":
			if len(chainArgs) != 0 {
				return nil, fmt.Errorf("toArray does not accept arguments")
			}
		case "project":
			if parsed.mode != "find" || len(chainArgs) != 1 {
				return nil, fmt.Errorf("project requires one projection object after find")
			}
			parsed.projection, err = mqlDocument(chainArgs[0], "project")
		case "sort":
			if parsed.mode != "find" || len(chainArgs) != 1 {
				return nil, fmt.Errorf("sort requires one sort object after find")
			}
			parsed.sort, err = mqlDocument(chainArgs[0], "sort")
		case "skip":
			if parsed.mode != "find" || len(chainArgs) != 1 {
				return nil, fmt.Errorf("skip requires one number after find")
			}
			parsed.baseSkip, err = mqlNonNegativeInteger(chainArgs[0], "skip")
		case "limit":
			if parsed.mode != "find" || len(chainArgs) != 1 {
				return nil, fmt.Errorf("limit requires one number after find")
			}
			parsed.limit, err = mqlPositiveInteger(chainArgs[0], "limit")
		default:
			return nil, fmt.Errorf("chained method %q is not supported in the read-only workbench", chain)
		}
		if err != nil {
			return nil, err
		}
	}
}

func (p *mqlParser) parseCollectionPrefix() (string, error) {
	p.skipSpace()
	start := p.pos
	identifier, err := p.readIdentifier()
	if err != nil || identifier != "db" {
		p.pos = start
		return "", nil
	}
	if !p.consume('.') {
		return "", p.errorf("expected a collection name after db")
	}
	if p.peekIdentifier("getCollection") {
		_, _ = p.readIdentifier()
		args, err := p.parseCallArguments()
		if err != nil {
			return "", fmt.Errorf("getCollection arguments: %w", err)
		}
		if len(args) != 1 {
			return "", fmt.Errorf("getCollection requires one collection name")
		}
		collection, ok := args[0].(string)
		if !ok || collection == "" {
			return "", fmt.Errorf("getCollection name must be a non-empty string")
		}
		if !p.consume('.') {
			return "", p.errorf("expected find or aggregate after getCollection")
		}
		return collection, nil
	}
	collection, err := p.readIdentifier()
	if err != nil {
		return "", fmt.Errorf("invalid collection name: %w", err)
	}
	if !p.consume('.') {
		return "", p.errorf("expected find or aggregate after the collection")
	}
	return collection, nil
}

func (p *mqlParser) parseCallArguments() ([]any, error) {
	p.skipSpace()
	if !p.consume('(') {
		return nil, p.errorf("expected '('")
	}
	args := make([]any, 0, 2)
	p.skipSpace()
	if p.consume(')') {
		return args, nil
	}
	for {
		value, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		args = append(args, value)
		p.skipSpace()
		if p.consume(')') {
			return args, nil
		}
		if !p.consume(',') {
			return nil, p.errorf("expected ',' or ')'")
		}
		p.skipSpace()
	}
}

func (p *mqlParser) parseValue() (any, error) {
	p.skipSpace()
	if p.done() {
		return nil, p.errorf("expected a MongoDB value")
	}
	switch p.source[p.pos] {
	case '{':
		return p.parseObject()
	case '[':
		return p.parseArray()
	case '"', '\'':
		return p.parseString()
	default:
		if p.source[p.pos] == '-' || p.source[p.pos] >= '0' && p.source[p.pos] <= '9' {
			return p.parseNumber()
		}
		identifier, err := p.readIdentifier()
		if err != nil {
			return nil, err
		}
		switch identifier {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		case "ObjectId", "ObjectID", "ISODate", "Date", "NumberInt", "NumberLong", "NumberDecimal", "NumberDouble":
			return p.parseBSONConstructor(identifier)
		default:
			return nil, p.errorf("unsupported identifier %q", identifier)
		}
	}
}

func (p *mqlParser) parseObject() (any, error) {
	p.pos++
	document := bson.M{}
	p.skipSpace()
	if p.consume('}') {
		return document, nil
	}
	for {
		p.skipSpace()
		var key string
		var err error
		if p.peek('"') || p.peek('\'') {
			key, err = p.parseString()
		} else {
			key, err = p.readObjectKey()
		}
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		if !p.consume(':') {
			return nil, p.errorf("expected ':' after %q", key)
		}
		value, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		document[key] = value
		p.skipSpace()
		if p.consume('}') {
			return convertExtendedJSON(document)
		}
		if !p.consume(',') {
			return nil, p.errorf("expected ',' or '}'")
		}
		p.skipSpace()
		if p.consume('}') {
			return convertExtendedJSON(document)
		}
	}
}

func (p *mqlParser) parseArray() (bson.A, error) {
	p.pos++
	array := bson.A{}
	p.skipSpace()
	if p.consume(']') {
		return array, nil
	}
	for {
		value, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		array = append(array, value)
		p.skipSpace()
		if p.consume(']') {
			return array, nil
		}
		if !p.consume(',') {
			return nil, p.errorf("expected ',' or ']'")
		}
		p.skipSpace()
		if p.consume(']') {
			return array, nil
		}
	}
}

func (p *mqlParser) parseString() (string, error) {
	quote := p.source[p.pos]
	p.pos++
	var builder strings.Builder
	for !p.done() {
		current := p.source[p.pos]
		p.pos++
		if current == quote {
			return builder.String(), nil
		}
		if current != '\\' {
			builder.WriteByte(current)
			continue
		}
		if p.done() {
			return "", p.errorf("unterminated escape")
		}
		escaped := p.source[p.pos]
		p.pos++
		switch escaped {
		case '\\', '\'', '"', '/':
			builder.WriteByte(escaped)
		case 'b':
			builder.WriteByte('\b')
		case 'f':
			builder.WriteByte('\f')
		case 'n':
			builder.WriteByte('\n')
		case 'r':
			builder.WriteByte('\r')
		case 't':
			builder.WriteByte('\t')
		case 'u':
			if p.pos+4 > len(p.source) {
				return "", p.errorf("incomplete unicode escape")
			}
			value, err := strconv.ParseUint(p.source[p.pos:p.pos+4], 16, 16)
			if err != nil {
				return "", p.errorf("invalid unicode escape")
			}
			p.pos += 4
			runes := []rune{rune(value)}
			if value >= 0xD800 && value <= 0xDBFF && p.pos+6 <= len(p.source) && p.source[p.pos:p.pos+2] == `\u` {
				low, err := strconv.ParseUint(p.source[p.pos+2:p.pos+6], 16, 16)
				if err == nil && low >= 0xDC00 && low <= 0xDFFF {
					runes = []rune{utf16.DecodeRune(rune(value), rune(low))}
					p.pos += 6
				}
			}
			builder.WriteRune(runes[0])
		default:
			return "", p.errorf("unsupported escape sequence")
		}
	}
	return "", p.errorf("unterminated string")
}

func (p *mqlParser) parseNumber() (any, error) {
	start := p.pos
	if p.consume('-') && p.done() {
		return nil, p.errorf("incomplete number")
	}
	hasFraction := false
	for !p.done() {
		current := p.source[p.pos]
		switch {
		case current >= '0' && current <= '9':
			p.pos++
		case current == '.', current == 'e', current == 'E', current == '+':
			hasFraction = true
			p.pos++
		default:
			goto parsed
		}
	}
parsed:
	text := p.source[start:p.pos]
	if hasFraction {
		value, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, p.errorf("invalid number")
		}
		return value, nil
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return nil, p.errorf("invalid integer")
	}
	return value, nil
}

func (p *mqlParser) parseBSONConstructor(name string) (any, error) {
	args, err := p.parseCallArguments()
	if err != nil {
		return nil, fmt.Errorf("%s arguments: %w", name, err)
	}
	if len(args) != 1 {
		return nil, fmt.Errorf("%s requires one argument", name)
	}
	switch name {
	case "ObjectId", "ObjectID":
		value, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("%s requires a hexadecimal string", name)
		}
		id, err := primitive.ObjectIDFromHex(value)
		if err != nil {
			return nil, fmt.Errorf("%s requires a valid ObjectId: %w", name, err)
		}
		return id, nil
	case "ISODate", "Date":
		value, ok := args[0].(string)
		if !ok {
			return nil, fmt.Errorf("%s requires an ISO date string", name)
		}
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			return nil, fmt.Errorf("%s requires an RFC3339 date: %w", name, err)
		}
		return primitive.NewDateTimeFromTime(parsed), nil
	case "NumberInt":
		value, err := strconv.ParseInt(fmt.Sprint(args[0]), 10, 32)
		return int32(value), err
	case "NumberLong":
		value, err := strconv.ParseInt(strings.Trim(fmt.Sprint(args[0]), `"`), 10, 64)
		return value, err
	case "NumberDecimal":
		value, err := primitive.ParseDecimal128(strings.Trim(fmt.Sprint(args[0]), `"`))
		return value, err
	case "NumberDouble":
		value, err := strconv.ParseFloat(strings.Trim(fmt.Sprint(args[0]), `"`), 64)
		return value, err
	default:
		return nil, fmt.Errorf("unsupported BSON constructor %q", name)
	}
}

func convertExtendedJSON(document bson.M) (any, error) {
	if len(document) != 1 {
		return document, nil
	}
	for marker, raw := range document {
		switch marker {
		case "$oid":
			value, ok := raw.(string)
			if !ok {
				return nil, fmt.Errorf("$oid must be a string")
			}
			return primitive.ObjectIDFromHex(value)
		case "$date":
			value, ok := raw.(string)
			if !ok {
				return nil, fmt.Errorf("$date must be an RFC3339 string")
			}
			parsed, err := time.Parse(time.RFC3339, value)
			return primitive.NewDateTimeFromTime(parsed), err
		case "$numberInt":
			value, err := strconv.ParseInt(fmt.Sprint(raw), 10, 32)
			return int32(value), err
		case "$numberLong":
			value, err := strconv.ParseInt(fmt.Sprint(raw), 10, 64)
			return value, err
		case "$numberDouble":
			return strconv.ParseFloat(fmt.Sprint(raw), 64)
		case "$numberDecimal":
			return primitive.ParseDecimal128(fmt.Sprint(raw))
		case "$binary":
			binary, ok := raw.(bson.M)
			if !ok {
				return document, nil
			}
			encoded, dataOK := binary["base64"].(string)
			subtype, subtypeOK := binary["subType"].(string)
			if !dataOK || !subtypeOK {
				return document, nil
			}
			data, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, err
			}
			kind, err := strconv.ParseUint(subtype, 16, 8)
			if err != nil {
				return nil, err
			}
			return primitive.Binary{Subtype: byte(kind), Data: data}, nil
		case "$regularExpression":
			regex, ok := raw.(bson.M)
			if !ok {
				return document, nil
			}
			pattern, patternOK := regex["pattern"].(string)
			options, optionsOK := regex["options"].(string)
			if !patternOK || !optionsOK {
				return document, nil
			}
			return primitive.Regex{Pattern: pattern, Options: options}, nil
		}
	}
	return document, nil
}

func mqlDocument(value any, field string) (bson.M, error) {
	switch document := value.(type) {
	case bson.M:
		return document, nil
	case primitive.ObjectID:
		return nil, fmt.Errorf("%s must be an object, got ObjectId", field)
	default:
		return nil, fmt.Errorf("%s must be an object", field)
	}
}

func mqlPositiveInteger(value any, field string) (int64, error) {
	number, err := mqlInteger(value, field)
	if err != nil {
		return 0, err
	}
	if number < 1 || number > maxQueryLimit {
		return 0, fmt.Errorf("%s must be between 1 and %d", field, maxQueryLimit)
	}
	return number, nil
}

func mqlNonNegativeInteger(value any, field string) (int64, error) {
	number, err := mqlInteger(value, field)
	if err != nil {
		return 0, err
	}
	if number < 0 || number > maxQueryLimit {
		return 0, fmt.Errorf("%s must be between 0 and %d", field, maxQueryLimit)
	}
	return number, nil
}

func mqlInteger(value any, field string) (int64, error) {
	switch number := value.(type) {
	case int64:
		return number, nil
	case int32:
		return int64(number), nil
	case float64:
		if number != float64(int64(number)) {
			return 0, fmt.Errorf("%s must be an integer", field)
		}
		return int64(number), nil
	default:
		return 0, fmt.Errorf("%s must be an integer", field)
	}
}

func (p *mqlParser) readObjectKey() (string, error) {
	start := p.pos
	if p.done() || !isIdentifierStart(p.source[p.pos]) {
		return "", p.errorf("expected a field name")
	}
	p.pos++
	for !p.done() {
		current := p.source[p.pos]
		if !isIdentifierPart(current) {
			break
		}
		p.pos++
	}
	return p.source[start:p.pos], nil
}

func (p *mqlParser) readIdentifier() (string, error) {
	p.skipSpace()
	start := p.pos
	if p.done() || !isIdentifierStart(p.source[p.pos]) {
		return "", p.errorf("expected an identifier")
	}
	p.pos++
	for !p.done() && isIdentifierPart(p.source[p.pos]) {
		p.pos++
	}
	return p.source[start:p.pos], nil
}

func (p *mqlParser) peekIdentifier(identifier string) bool {
	start := p.pos
	value, err := p.readIdentifier()
	p.pos = start
	return err == nil && value == identifier
}

func (p *mqlParser) skipSpace() {
	for !p.done() {
		switch p.source[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *mqlParser) consume(expected byte) bool {
	p.skipSpace()
	if p.done() || p.source[p.pos] != expected {
		return false
	}
	p.pos++
	return true
}

func (p *mqlParser) peek(expected byte) bool {
	return !p.done() && p.source[p.pos] == expected
}

func (p *mqlParser) done() bool {
	return p.pos >= len(p.source)
}

func (p *mqlParser) errorf(format string, args ...any) error {
	line, column := 1, 1
	for _, r := range p.source[:p.pos] {
		if r == '\n' {
			line++
			column = 1
		} else {
			column++
		}
	}
	return fmt.Errorf("line %d, column %d: %s", line, column, fmt.Sprintf(format, args...))
}

func isIdentifierStart(value byte) bool {
	return value == '$' || value == '_' || value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z'
}

func isIdentifierPart(value byte) bool {
	return isIdentifierStart(value) || value >= '0' && value <= '9' || value == '-'
}
