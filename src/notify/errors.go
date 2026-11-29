package notify

import "errors"

var (
	ErrDuplicateTransport          = errors.New("notification transport already registered")
	ErrUnknownTransport            = errors.New("notification transport not registered")
	ErrInvalidEvent                = errors.New("invalid notification event")
	ErrSMTPUnavailable             = errors.New("SMTP is not configured or available")
	ErrUnsafeWebhook               = errors.New("webhook URL is not permitted")
	ErrWeakWebhookSecret           = errors.New("webhook signing secret must contain at least 32 bytes")
	ErrInvalidTemplate             = errors.New("email template is invalid")
	ErrWebhookQueueFull            = errors.New("webhook delivery queue is full")
	ErrInvalidWebhookRetrySchedule = errors.New("invalid webhook retry schedule")
)
