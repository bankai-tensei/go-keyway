package jobqueue_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/bankai-tensei/go-keyway/internal/platform/jobqueue"
	"github.com/bankai-tensei/go-keyway/internal/platform/logger"
)

const prefix = "https://sqs.ap-northeast-1.amazonaws.com/123456789012/go-keyway-dev-job-"

type pingJob struct {
	ID string `json:"id"`
}

func (pingJob) JobName() string { return "ping" }

type unregisteredJob struct{}

func (unregisteredJob) JobName() string { return "unregistered" }

type fakeSQS struct {
	in  []*sqs.SendMessageInput
	err error
}

func (f *fakeSQS) SendMessage(_ context.Context, in *sqs.SendMessageInput, _ ...func(*sqs.Options)) (*sqs.SendMessageOutput, error) {
	f.in = append(f.in, in)
	return &sqs.SendMessageOutput{}, f.err
}

func TestSQSEnqueue(t *testing.T) {
	fake := &fakeSQS{}
	q := jobqueue.NewSQS(fake, prefix, func(n string) bool { return n == "ping" })
	if err := q.Check([]string{"ping"}); err != nil {
		t.Fatal(err)
	}
	ctx := logger.WithRequestID(t.Context(), "req-1")
	if err := q.Enqueue(ctx, pingJob{ID: "n1"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.in) != 1 {
		t.Fatalf("sent %d messages", len(fake.in))
	}
	in := fake.in[0]
	if got := aws.ToString(in.QueueUrl); got != prefix+"ping" {
		t.Errorf("QueueUrl = %q", got)
	}
	if got := aws.ToString(in.MessageBody); got != `{"id":"n1"}` {
		t.Errorf("body = %q", got)
	}
	if got := aws.ToString(in.MessageAttributes[jobqueue.AttrJob].StringValue); got != "ping" {
		t.Errorf("job attribute = %q", got)
	}
	if got := aws.ToString(in.MessageAttributes[jobqueue.AttrRequestID].StringValue); got != "req-1" {
		t.Errorf("request_id attribute = %q", got)
	}

	// Without a request ID the attribute is omitted (SQS rejects empty values).
	if err := q.Enqueue(t.Context(), pingJob{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := fake.in[1].MessageAttributes[jobqueue.AttrRequestID]; ok {
		t.Error("request_id attribute sent without a request ID")
	}

	if err := q.Enqueue(t.Context(), unregisteredJob{}); err == nil || !strings.Contains(err.Error(), `"unregistered" has no registered handler`) {
		t.Errorf("unregistered job: err = %v", err)
	}
	fake.err = errors.New("throttled")
	if err := q.Enqueue(t.Context(), pingJob{}); err == nil || !strings.Contains(err.Error(), "throttled") {
		t.Errorf("send failure: err = %v", err)
	}
}

func TestCheckFailsFastOnUnresolvableQueues(t *testing.T) {
	for _, tt := range []struct{ prefix, job string }{
		{"http://sqs.example.com/1/q-", "ping"},
		{"https:///1/q-", "ping"},
		{prefix + strings.Repeat("x", 60) + "-", "ping"}, // queue name over 80 characters
		{prefix, "Not_Valid"},
	} {
		q := jobqueue.NewSQS(&fakeSQS{}, tt.prefix, func(string) bool { return true })
		if err := q.Check([]string{tt.job}); err == nil {
			t.Errorf("Check(%q, %q) = nil error", tt.prefix, tt.job)
		}
	}
}
