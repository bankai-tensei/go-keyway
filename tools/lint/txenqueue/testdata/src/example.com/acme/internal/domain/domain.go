// Package domain: the template copied under another module path.
package domain

type JobPayload interface{ JobName() string }

type PingJob struct{}

func (PingJob) JobName() string { return "ping" }
