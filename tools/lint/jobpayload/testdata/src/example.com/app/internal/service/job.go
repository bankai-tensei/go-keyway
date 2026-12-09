package service

import "example.com/app/internal/domain"

// A payload declared outside internal/domain escapes the shape check, so
// it is reported wherever it is.
type SendMailJob struct { // want `jobpayload: SendMailJob implements domain.JobPayload outside internal/domain`
	Body string
}

func (SendMailJob) JobName() string { return "send_mail" }

// Structural: no import of domain is needed to implement it.
type ptrJob struct{} // want `jobpayload: ptrJob implements domain.JobPayload outside internal/domain`

func (*ptrJob) JobName() string { return "ptr" }

// A different signature is not a JobPayload.
type notAJob struct{}

func (notAJob) JobName() int { return 0 }

// Interfaces are not payloads.
type payloadLike interface{ JobName() string }

var _ domain.JobPayload = SendMailJob{}
var _ payloadLike = SendMailJob{}
