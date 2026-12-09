package service

// Test doubles may implement JobPayload anywhere: they never reach a queue.
type pingJob struct{ N int }

func (pingJob) JobName() string { return "ping" }
