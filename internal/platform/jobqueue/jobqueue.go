// Package jobqueue is the wire format of a queued job and the SQS
// implementation of service.JobEnqueuer.
//
// A job is one SQS message:
//
//	body                  the payload as JSON (domain.JobPayload)
//	attribute job         the job name (String); the worker dispatches on it
//	attribute request_id  the request ID of the enqueuing context (String,
//	                      omitted when there is none); the worker logs with it
//
// One queue per job, at URL <JOB_QUEUE_URL_PREFIX><job name>
// (QueueURL), created by infra/ (k.addJob). The inline enqueuer
// (internal/platform/lambdaevent) builds the same message without SQS.
package jobqueue

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/bankai-tensei/go-keyway/internal/domain"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

// Message attribute names.
const (
	AttrJob       = "job"
	AttrRequestID = "request_id"
)

// Message is a job ready to be queued.
type Message struct {
	Job       string // job name, domain.JobPayload.JobName()
	Body      []byte // JSON payload
	RequestID string // request ID of the enqueuing context, or ""
}

// Encode turns p into a Message, taking the request ID from ctx.
func Encode(ctx context.Context, p domain.JobPayload) (Message, error) {
	if p == nil {
		return Message{}, fmt.Errorf("jobqueue: nil payload")
	}
	name := p.JobName()
	if !domain.ValidJobName(name) {
		return Message{}, fmt.Errorf("jobqueue: invalid job name %q (%T)", name, p)
	}
	body, err := json.Marshal(p)
	if err != nil {
		return Message{}, fmt.Errorf("jobqueue: encode %q payload: %w", name, err)
	}
	return Message{Job: name, Body: body, RequestID: logger.RequestID(ctx)}, nil
}

// QueueURL returns the queue URL of a job: prefix + name.
func QueueURL(prefix, name string) (string, error) {
	if !domain.ValidJobName(name) {
		return "", fmt.Errorf("jobqueue: invalid job name %q", name)
	}
	u, err := url.Parse(prefix + name)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", fmt.Errorf("jobqueue: %q + %q is not an https queue URL", prefix, name)
	}
	// SQS queue names: up to 80 characters of [A-Za-z0-9_-].
	queue := u.Path[strings.LastIndex(u.Path, "/")+1:]
	if len(queue) == 0 || len(queue) > 80 || strings.Trim(queue, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") != "" {
		return "", fmt.Errorf("jobqueue: %q is not a valid SQS queue name (from prefix %q)", queue, prefix)
	}
	return u.String(), nil
}

// SendMessageAPI is the part of *sqs.Client that SQS uses.
type SendMessageAPI interface {
	SendMessage(ctx context.Context, in *sqs.SendMessageInput, optFns ...func(*sqs.Options)) (*sqs.SendMessageOutput, error)
}

// SQS sends each job to its queue. Build it with NewSQS.
type SQS struct {
	client SendMessageAPI
	prefix string
	has    func(name string) bool
}

// NewSQS returns an enqueuer sending job <name> to the queue at
// prefix+<name>. has reports whether a job is registered
// ((*job.Registry).Has); Enqueue rejects other jobs, which no worker would
// ever process. has is consulted on every Enqueue, so handlers may be
// registered after the enqueuer is built (internal/app must: services need
// the enqueuer, and job handlers need the services). Call Check once
// registration is complete.
func NewSQS(client SendMessageAPI, prefix string, has func(name string) bool) *SQS {
	return &SQS{client: client, prefix: prefix, has: has}
}

// Check fails if the queue URL of one of jobs (the registered job names)
// cannot be derived from the prefix, so a bad JOB_QUEUE_URL_PREFIX or job
// name stops the process at startup instead of failing the first Enqueue.
func (q *SQS) Check(jobs []string) error {
	for _, name := range jobs {
		if _, err := QueueURL(q.prefix, name); err != nil {
			return err
		}
	}
	return nil
}

// Enqueue sends p to its job's queue.
func (q *SQS) Enqueue(ctx context.Context, p domain.JobPayload) error {
	m, err := Encode(ctx, p)
	if err != nil {
		return err
	}
	if !q.has(m.Job) {
		return fmt.Errorf("jobqueue: job %q has no registered handler (register it in internal/app/jobs.go)", m.Job)
	}
	queueURL, err := QueueURL(q.prefix, m.Job)
	if err != nil {
		return err
	}
	attrs := map[string]sqstypes.MessageAttributeValue{
		AttrJob: {DataType: aws.String("String"), StringValue: aws.String(m.Job)},
	}
	if m.RequestID != "" {
		attrs[AttrRequestID] = sqstypes.MessageAttributeValue{DataType: aws.String("String"), StringValue: aws.String(m.RequestID)}
	}
	if _, err := q.client.SendMessage(ctx, &sqs.SendMessageInput{
		QueueUrl:          aws.String(queueURL),
		MessageBody:       aws.String(string(m.Body)),
		MessageAttributes: attrs,
	}); err != nil {
		return fmt.Errorf("jobqueue: send job %q: %w", m.Job, err)
	}
	return nil
}
