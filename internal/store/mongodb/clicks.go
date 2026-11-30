// Package mongodb implements MongoDB-backed click persistence.
package mongodb

import (
	"context"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/skskuzan/rd-linkforge/internal/click"
)

const clickTTLSeconds = 90 * 24 * 60 * 60

// ClickStore persists click events and is safe for concurrent use.
type ClickStore struct {
	collection *mongo.Collection
}

var _ click.Store = (*ClickStore)(nil)

type clickDocument struct {
	Code      string    `bson:"code"`
	At        time.Time `bson:"ts"`
	IPHash    string    `bson:"ip_hash"`
	UserAgent string    `bson:"user_agent"`
	Referer   string    `bson:"referer"`
	Country   string    `bson:"country"`
}

func NewClickStore(db *mongo.Database) *ClickStore {
	return &ClickStore{
		collection: db.Collection("clicks"),
	}
}

// EnsureIndexes creates missing indexes and can be run repeatedly.
func (s *ClickStore) EnsureIndexes(ctx context.Context) error {
	indexes := []mongo.IndexModel{
		{
			Keys: bson.D{
				{Key: "code", Value: 1},
				{Key: "ts", Value: 1},
			},
		},
		{
			Keys: bson.D{
				{Key: "ts", Value: 1},
			},
			Options: options.Index().
				SetExpireAfterSeconds(clickTTLSeconds),
		},
	}

	if _, err := s.collection.Indexes().CreateMany(
		ctx,
		indexes,
	); err != nil {
		return fmt.Errorf("create click indexes: %w", err)
	}

	return nil
}

func (s *ClickStore) Append(
	ctx context.Context,
	batch []click.Click,
) error {
	if len(batch) == 0 {
		return nil
	}

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("append clicks: %w", err)
	}

	documents := make([]clickDocument, 0, len(batch))

	for _, c := range batch {
		documents = append(documents, clickDocument{
			Code:      c.Code,
			At:        c.At.UTC(),
			IPHash:    c.IPHash,
			UserAgent: c.UserAgent,
			Referer:   c.Referer,
			Country:   c.Country,
		})
	}

	if _, err := s.collection.InsertMany(
		ctx,
		documents,
	); err != nil {
		return fmt.Errorf("append clicks: %w", err)
	}

	return nil
}

func (s *ClickStore) Range(
	ctx context.Context,
	code string,
	w click.Window,
) ([]click.Click, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("find clicks: %w", err)
	}

	filter := bson.D{
		{Key: "code", Value: code},
		{
			Key: "ts",
			Value: bson.D{
				{Key: "$gte", Value: w.From.UTC()},
				{Key: "$lt", Value: w.To.UTC()},
			},
		},
	}

	opts := options.Find().SetSort(
		bson.D{{Key: "ts", Value: 1}},
	)

	cursor, err := s.collection.Find(ctx, filter, opts)
	if err != nil {
		return nil, fmt.Errorf("find clicks: %w", err)
	}

	var documents []clickDocument

	if err := cursor.All(ctx, &documents); err != nil {
		return nil, fmt.Errorf("read clicks: %w", err)
	}

	result := make([]click.Click, 0, len(documents))

	for _, d := range documents {
		result = append(result, click.Click{
			Code:      d.Code,
			At:        d.At.UTC(),
			IPHash:    d.IPHash,
			UserAgent: d.UserAgent,
			Referer:   d.Referer,
			Country:   d.Country,
		})
	}

	return result, nil
}
