package taskexec

import "time"

func RetryBackoff(retryCount int) time.Duration {
	switch {
	case retryCount <= 0:
		return 3 * time.Second
	case retryCount == 1:
		return 10 * time.Second
	default:
		return 60 * time.Second
	}
}
