package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// AccountImageQuotaWindow holds the current per-account, per-backend image
// quota snapshot. It is a passive observation store: remaining is nullable
// because an unknown quota must never be read as zero.
type AccountImageQuotaWindow struct {
	ent.Schema
}

func (AccountImageQuotaWindow) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Table: "account_image_quota_windows"},
	}
}

func (AccountImageQuotaWindow) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("account_id"),
		field.String("backend_id").MaxLen(32),
		field.String("quota_kind").MaxLen(32),
		field.String("window_kind").MaxLen(16).Default("unknown"),
		field.Int("limit_total").Optional().Nillable(),
		field.Int("remaining").Optional().Nillable(),
		field.Int("used").Optional().Nillable(),
		field.Time("resets_at").Optional().Nillable().SchemaType(map[string]string{dialect.Postgres: "timestamptz"}),
		field.Time("window_started_at").Optional().Nillable().SchemaType(map[string]string{dialect.Postgres: "timestamptz"}),
		field.Time("observed_at").SchemaType(map[string]string{dialect.Postgres: "timestamptz"}),
		field.String("source").MaxLen(32).Default(""),
		field.String("confidence").MaxLen(16).Default("estimated"),
		field.String("last_error_code").Optional().Nillable().MaxLen(64),
		field.Time("created_at").Immutable().Default(time.Now).SchemaType(map[string]string{dialect.Postgres: "timestamptz"}),
		field.Time("updated_at").Default(time.Now).UpdateDefault(time.Now).SchemaType(map[string]string{dialect.Postgres: "timestamptz"}),
	}
}

func (AccountImageQuotaWindow) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("account_id", "backend_id", "quota_kind").Unique(),
		index.Fields("backend_id", "remaining", "resets_at"),
		index.Fields("resets_at"),
	}
}
