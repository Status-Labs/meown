package api

// Request bodies. Named so the OpenAPI spec is generated from the same types the handlers decode.

// Credentials signs up or logs in. display_name is optional (signup only).
type Credentials struct {
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name,omitempty"`
	// Invite is a workspace invite code; sign-up needs one when the server is invite-only.
	Invite string `json:"invite,omitempty"`
}

// UsernameRequest names a user.
type UsernameRequest struct {
	Username string `json:"username"`
}

// SendMessageRequest posts a message. body may be empty when attachment_ids are given.
type SendMessageRequest struct {
	Body          string  `json:"body"`
	ClientID      *string `json:"client_id"`
	AttachmentIDs []int64 `json:"attachment_ids"`
	ReplyToID     *int64  `json:"reply_to_id"`
}

// EditMessageRequest replaces a message's text.
type EditMessageRequest struct {
	Body string `json:"body"`
}

// ReadRequest moves your read position.
type ReadRequest struct {
	MessageID int64 `json:"message_id"`
}

// NameRequest creates a workspace.
type NameRequest struct {
	Name string `json:"name"`
}

// CreateChannelRequest creates a channel. Names: a-z, 0-9, - and _, up to 40.
type CreateChannelRequest struct {
	Name    string `json:"name"`
	Private bool   `json:"private"`
}

// CreateInviteRequest makes an invite link. Guests need channel_ids.
type CreateInviteRequest struct {
	Role       string  `json:"role"`
	ChannelIDs []int64 `json:"channel_ids"`
}

// UpdateMeRequest changes your profile.
type UpdateMeRequest struct {
	DisplayName *string `json:"display_name"`
}
