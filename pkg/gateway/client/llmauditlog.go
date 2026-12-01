package client

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/obot-platform/obot/pkg/gateway/types"
	"gorm.io/gorm"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apiserver/pkg/storage/value"
)

const (
	defaultLLMAuditLogBatchSize  = 100
	defaultLLMAuditLogBufferSize = 3 * defaultLLMAuditLogBatchSize
)

var (
	llmAuditLogGroupResource = schema.GroupResource{
		Group:    "obot.obot.ai",
		Resource: "llmauditlogs",
	}
)

type llmAuditEntry struct {
	log types.LLMAuditLog
}

type LLMAuditLogOptions struct {
	ScheduledExport *AuditLogExportQuery

	WithSensitiveFields bool
	HideModelsRequests  bool
	APIKeyID            []uint
	// UserID matches the user or the agent that made the request. A value is a user's ID, or "agent:<id>" for an
	// agent.
	UserID []string
	// IncludeOnBehalfOf makes the users in UserID also match the requests agents made on their behalf.
	IncludeOnBehalfOf bool
	// OnBehalfOf matches the requests that agents made on behalf of any of these users, by ID. Like every other
	// filter, it narrows the others: with an agent in UserID, it selects that agent's requests for these users.
	OnBehalfOf []string
	// ActorKind matches the kind of principal that made the request, "user" or "agent". Rows of a deleted agent still
	// match.
	ActorKind       []string
	ModelProvider   []string
	TargetModel     []string
	ServedProvider  []string
	RequestPath     []string
	ResponseStatus  []int
	Outcome         []string
	UserAgent       []string
	ClientSessionID []string
	// MessagePolicyTriggered filters on the message policy flag of rows recorded before
	// message policies became guardrails. Only scheduled exports that set it use it.
	MessagePolicyTriggered []bool
	Query                  string
	StartTime              time.Time
	EndTime                time.Time
	Limit                  int
	Offset                 int
	SortBy                 string
	SortOrder              string
}

func (c *Client) LLMAuditLogEnabled() bool {
	return c != nil && c.llmAuditEnabled
}

func (c *Client) LogLLMAuditEntry(auditLog types.LLMAuditLog) {
	if !c.LLMAuditLogEnabled() {
		return
	}
	if c.llmAuditEntries == nil {
		slog.Warn("dropping LLM audit log: writer is not configured")
		return
	}

	// Never let audit logging block an LLM request. A full channel means the
	// writer is behind for long enough that keeping request latency matters more.
	select {
	case c.llmAuditEntries <- llmAuditEntry{log: auditLog}:
	default:
		slog.Warn("dropping LLM audit log: buffer is full")
	}
}

func (c *Client) InsertLLMAuditLog(ctx context.Context, auditLog *types.LLMAuditLog) error {
	if auditLog == nil {
		return nil
	}
	return c.insertLLMAuditLogs(ctx, []types.LLMAuditLog{*auditLog})
}

func (c *Client) GetLLMAuditLogs(ctx context.Context, opts LLMAuditLogOptions) ([]types.LLMAuditLog, int64, error) {
	var logs []types.LLMAuditLog

	db := c.db.WithContext(ctx).Model(&types.LLMAuditLog{})
	db = applyLLMAuditLogOptions(db, opts)
	if !opts.WithSensitiveFields {
		db = omitLLMAuditLogSensitiveFields(db)
	}

	var total int64
	if opts.ScheduledExport == nil {
		if err := db.Count(&total).Error; err != nil {
			return nil, 0, err
		}
	}

	if opts.Limit > 0 {
		db = db.Limit(opts.Limit)
	}
	if opts.Offset > 0 {
		db = db.Offset(opts.Offset)
	}

	sortBy := opts.SortBy
	validSortFields := map[string]struct{}{
		"created_at":        {},
		"user_id":           {},
		"model_provider":    {},
		"target_model":      {},
		"served_provider":   {},
		"served_model":      {},
		"request_path":      {},
		"response_status":   {},
		"outcome":           {},
		"user_agent":        {},
		"client_session_id": {},
	}
	if _, ok := validSortFields[sortBy]; !ok {
		sortBy = "created_at"
	}
	sortOrder := "DESC"
	if opts.SortOrder == "asc" {
		sortOrder = "ASC"
	}
	if opts.ScheduledExport != nil {
		sortBy, sortOrder = "id", "ASC"
	}
	db = db.Order(sortBy + " " + sortOrder)
	if err := db.Find(&logs).Error; err != nil {
		return nil, 0, err
	}
	if err := c.enrichLLMAuditLogAPIKeyRevocation(ctx, logs); err != nil {
		return nil, 0, err
	}
	if err := c.enrichLLMAuditLogAgentNames(ctx, logs); err != nil {
		return nil, 0, err
	}
	for i := range logs {
		if err := c.prepareLLMAuditLog(ctx, &logs[i], opts.WithSensitiveFields); err != nil {
			return nil, 0, err
		}
	}

	return logs, total, nil
}

func (c *Client) GetLLMAuditLog(ctx context.Context, id string, withSensitiveFields bool) (*types.LLMAuditLog, error) {
	var log types.LLMAuditLog
	db := c.db.WithContext(ctx)
	if !withSensitiveFields {
		db = omitLLMAuditLogSensitiveFields(db)
	}
	if err := db.First(&log, "id = ?", id).Error; err != nil {
		return nil, err
	}
	logs := []types.LLMAuditLog{log}
	if err := c.enrichLLMAuditLogAPIKeyRevocation(ctx, logs); err != nil {
		return nil, err
	}
	if err := c.enrichLLMAuditLogAgentNames(ctx, logs); err != nil {
		return nil, err
	}
	log = logs[0]
	if err := c.prepareLLMAuditLog(ctx, &log, withSensitiveFields); err != nil {
		return nil, err
	}
	return &log, nil
}

func (c *Client) GetLLMAuditLogFilterOptions(ctx context.Context, option string, opts LLMAuditLogOptions, exclude ...any) ([]string, error) {
	// actor_kind is the public name of the principal kind column. An agent's requests have no user_id, so the user_id
	// options are the principals in their storage encoding, which the user_id filter takes.
	column := option
	switch option {
	case "actor_kind":
		column = "principal_kind"
	case "user_id":
		column = ownerExpr
	}
	db := c.db.WithContext(ctx).Model(&types.LLMAuditLog{}).Distinct(column)
	db = applyLLMAuditLogOptions(db, opts)

	if option == "on_behalf_of" {
		// The empty value is never an option. on_behalf_of <> '' is written as a literal, the predicate of the partial
		// index on on_behalf_of (ownerFilter), so that the planner can use it in a generic plan too, where a bound
		// parameter could be anything.
		db = db.Where("on_behalf_of <> ''")
		exclude = slices.DeleteFunc(slices.Clone(exclude), func(value any) bool { return value == "" })
	}
	if len(exclude) > 0 {
		db = db.Where(column+" NOT IN ?", exclude)
	}
	if opts.Limit > 0 {
		db = db.Order(column).Limit(opts.Limit)
	}

	var result []string
	return result, db.Select(column).Scan(&result).Error
}

func (c *Client) prepareLLMAuditLog(ctx context.Context, log *types.LLMAuditLog, withSensitiveFields bool) error {
	if withSensitiveFields {
		if err := c.decryptLLMAuditLog(ctx, log); err != nil {
			return fmt.Errorf("failed to decrypt LLM audit log: %w", err)
		}
		return nil
	}
	log.RequestHeaders = nil
	log.RequestBody = nil
	log.PolicyModifiedRequestBody = nil
	log.ResponseHeaders = nil
	log.ResponseBody = nil
	return nil
}

func omitLLMAuditLogSensitiveFields(db *gorm.DB) *gorm.DB {
	return db.Omit("request_headers", "request_body", "policy_modified_request_body", "response_headers", "response_body")
}

func (c *Client) runLLMAuditPersistenceLoop(ctx context.Context, batchSize int, flushInterval time.Duration) {
	if c.llmAuditEntries == nil {
		return
	}
	if batchSize <= 0 {
		batchSize = defaultLLMAuditLogBatchSize
	}
	if flushInterval <= 0 {
		flushInterval = time.Second
	}

	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	batch := make([]llmAuditEntry, 0, batchSize)
	// Hand the local partial batch to CloseContext after this loop has been joined.
	defer func() { c.llmAuditPartial = batch }()

	for {
		select {
		case <-ctx.Done():
			return
		case entry := <-c.llmAuditEntries:
			batch = append(batch, entry)
			batch = c.drainQueuedLLMAuditEntries(batch, batchSize)
			if len(batch) >= batchSize {
				batch = c.flushLLMAuditBatch(ctx, batch)
			}
		case <-ticker.C:
			batch = c.flushLLMAuditBatch(ctx, batch)
		}
	}
}

func applyLLMAuditLogOptions(db *gorm.DB, opts LLMAuditLogOptions) *gorm.DB {
	if opts.HideModelsRequests {
		db = db.Where("request_path NOT LIKE ? AND request_path NOT LIKE ?", "%/models", "%/models/")
	}
	if opts.Query != "" {
		searchTerm := "%" + opts.Query + "%"
		like := "LIKE"
		if db.Name() == "postgres" {
			like = "ILIKE"
		}
		query := `user_id %[1]s ? OR (principal_kind = 'agent' AND principal_id %[1]s ?) OR ` + agentDisplayNameCondition("%[1]s") + ` OR model_provider %[1]s ? OR model_id %[1]s ? OR target_model %[1]s ? OR served_provider %[1]s ? OR served_model %[1]s ? OR provider_key %[1]s ? OR request_path %[1]s ? OR response_id %[1]s ? OR outcome %[1]s ? OR error %[1]s ? OR request_id %[1]s ? OR user_agent %[1]s ? OR client_session_id %[1]s ? OR client_ip %[1]s ?`
		args := make([]any, strings.Count(query, "%[1]s ?"))
		for i := range args {
			args[i] = searchTerm
		}
		if responseStatus, err := strconv.Atoi(opts.Query); err == nil {
			query += " OR response_status = ?"
			args = append(args, responseStatus)
		}
		db = db.Where(fmt.Sprintf(query, like), args...)
	}
	db = applyOwnerFilter(db, opts.UserID, opts.IncludeOnBehalfOf)
	db = applyOnBehalfOfFilter(db, opts.OnBehalfOf)
	db = applyActorFilters(db, opts.ActorKind)
	if len(opts.APIKeyID) > 0 {
		db = db.Where("api_key_id IN (?)", opts.APIKeyID)
	}
	if len(opts.ModelProvider) > 0 {
		db = db.Where("model_provider IN (?)", opts.ModelProvider)
	}
	if len(opts.TargetModel) > 0 {
		db = db.Where("target_model IN (?)", opts.TargetModel)
	}
	if len(opts.ServedProvider) > 0 {
		db = db.Where("served_provider IN (?)", opts.ServedProvider)
	}
	if len(opts.RequestPath) > 0 {
		db = db.Where("request_path IN (?)", opts.RequestPath)
	}
	if len(opts.ResponseStatus) > 0 {
		db = db.Where("response_status IN (?)", opts.ResponseStatus)
	}
	if len(opts.Outcome) > 0 {
		db = db.Where("outcome IN (?)", opts.Outcome)
	}
	if len(opts.UserAgent) > 0 {
		db = db.Where("user_agent IN (?)", opts.UserAgent)
	}
	if len(opts.ClientSessionID) > 0 {
		db = db.Where("client_session_id IN (?)", opts.ClientSessionID)
	}
	if len(opts.MessagePolicyTriggered) > 0 {
		db = db.Where("message_policy_triggered IN (?)", opts.MessagePolicyTriggered)
	}
	if opts.ScheduledExport != nil {
		db = applyScheduledAuditLogQuery(db, opts.ScheduledExport, opts.StartTime, opts.EndTime)
	} else {
		if !opts.StartTime.IsZero() {
			db = db.Where("created_at >= ?", opts.StartTime.UTC())
		}
		if !opts.EndTime.IsZero() {
			db = db.Where("created_at < ?", opts.EndTime.UTC())
		}
	}
	return db
}

func (c *Client) drainQueuedLLMAuditEntries(batch []llmAuditEntry, batchSize int) []llmAuditEntry {
	for len(batch) < batchSize {
		select {
		case entry := <-c.llmAuditEntries:
			batch = append(batch, entry)
		default:
			return batch
		}
	}
	return batch
}

func (c *Client) flushLLMAuditBatch(ctx context.Context, batch []llmAuditEntry) []llmAuditEntry {
	if len(batch) == 0 {
		return batch
	}
	if err := c.writeAuditLogs(ctx, func(ctx context.Context) error {
		return c.persistLLMAuditLogs(ctx, batch)
	}); err != nil {
		slog.Error("Failed to persist LLM audit logs", "error", err)
		if ctx.Err() != nil {
			// Shutdown cancellation leaves the batch available for the final shared-budget drain.
			return batch
		}
	}
	return batch[:0]
}

func (c *Client) persistQueuedLLMAuditLogs(ctx context.Context) error {
	if c.llmAuditEntries == nil {
		return nil
	}

	batchSize := c.llmAuditBatchSize
	if batchSize <= 0 {
		batchSize = defaultLLMAuditLogBatchSize
	}
	batch := c.llmAuditPartial
	defer func() { c.llmAuditPartial = batch }()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		batch = c.drainQueuedLLMAuditEntries(batch, batchSize)
		if len(batch) == 0 {
			return nil
		}
		if err := c.persistLLMAuditLogs(ctx, batch); err != nil {
			return err
		}
		batch = nil
	}
}

func (c *Client) persistLLMAuditLogs(ctx context.Context, entries []llmAuditEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	logs := make([]types.LLMAuditLog, len(entries))
	for i, entry := range entries {
		logs[i] = entry.log
		logs[i].CreatedAt = logs[i].CreatedAt.UTC()
	}
	return c.insertLLMAuditLogs(ctx, logs)
}

func (c *Client) insertLLMAuditLogs(ctx context.Context, logs []types.LLMAuditLog) error {
	if len(logs) == 0 {
		return nil
	}
	if c.encryptionConfig != nil && c.encryptionConfig.Transformers[llmAuditLogGroupResource] != nil {
		for i := range logs {
			if err := c.encryptLLMAuditLog(ctx, &logs[i]); err != nil {
				return err
			}
		}
	}
	batchSize := c.llmAuditBatchSize
	if batchSize <= 0 {
		batchSize = defaultLLMAuditLogBatchSize
	}
	return c.db.WithContext(ctx).CreateInBatches(logs, batchSize).Error
}

func (c *Client) deleteOldLLMAuditLogs(ctx context.Context, now time.Time, retentionDays int) error {
	if retentionDays <= 0 {
		return nil
	}

	cutoff := now.Truncate(24*time.Hour).AddDate(0, 0, -retentionDays)

	for {
		result := c.db.WithContext(ctx).Exec(
			"DELETE FROM llm_audit_logs WHERE id IN (SELECT id FROM llm_audit_logs WHERE created_at < ? LIMIT ?)",
			cutoff, c.auditLogDeleteBatchSize,
		)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected < int64(c.auditLogDeleteBatchSize) {
			return nil
		}
	}
}

func (c *Client) encryptLLMAuditLog(ctx context.Context, log *types.LLMAuditLog) error {
	if c.encryptionConfig == nil {
		return nil
	}

	transformer := c.encryptionConfig.Transformers[llmAuditLogGroupResource]
	if transformer == nil {
		return nil
	}

	dataCtx := llmAuditLogDataCtx(log)
	errs := []error{
		encryptRawMessageField(ctx, transformer, dataCtx, &log.RequestHeaders),
		encryptRawMessageField(ctx, transformer, dataCtx, &log.RequestBody),
		encryptRawMessageField(ctx, transformer, dataCtx, &log.PolicyModifiedRequestBody),
		encryptRawMessageField(ctx, transformer, dataCtx, &log.ResponseHeaders),
		encryptRawMessageField(ctx, transformer, dataCtx, &log.ResponseBody),
	}
	log.Encrypted = true

	return errors.Join(errs...)
}

func (c *Client) decryptLLMAuditLog(ctx context.Context, log *types.LLMAuditLog) error {
	if !log.Encrypted || c.encryptionConfig == nil {
		return nil
	}

	transformer := c.encryptionConfig.Transformers[llmAuditLogGroupResource]
	if transformer == nil {
		return nil
	}

	dataCtx := llmAuditLogDataCtx(log)
	errs := []error{
		decryptRawMessageField(ctx, transformer, dataCtx, &log.RequestHeaders),
		decryptRawMessageField(ctx, transformer, dataCtx, &log.RequestBody),
		decryptRawMessageField(ctx, transformer, dataCtx, &log.PolicyModifiedRequestBody),
		decryptRawMessageField(ctx, transformer, dataCtx, &log.ResponseHeaders),
		decryptRawMessageField(ctx, transformer, dataCtx, &log.ResponseBody),
	}

	return errors.Join(errs...)
}

func llmAuditLogDataCtx(log *types.LLMAuditLog) value.Context {
	return value.DefaultContext(fmt.Sprintf("%s/%s/%s", llmAuditLogGroupResource.String(), log.ID, log.UserID))
}
