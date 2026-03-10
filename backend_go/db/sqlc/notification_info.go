package sqlc

// Methods to satisfy notify.NotificationInfoLike so the notify package
// can build AlertContext without importing sqlc.

func (r GetUserNotificationInfoRow) GetEmail() string            { return r.Email }
func (r GetUserNotificationInfoRow) GetNotifyEmail() bool        { return r.NotifyEmail }
func (r GetUserNotificationInfoRow) GetNotifyDiscord() bool      { return r.NotifyDiscord }
func (r GetUserNotificationInfoRow) GetDiscordChannelID() string { return r.DiscordChannelID.String }
func (r GetUserNotificationInfoRow) GetDiscordUserID() string    { return r.DiscordUserID.String }
