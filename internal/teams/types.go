package teams

import "time"

// The parts of Graph's resources the provider reads.

type identity struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
}

type identitySet struct {
	User        *identity `json:"user"`
	Application *identity `json:"application"`
}

type itemBody struct {
	ContentType string `json:"contentType"`
	Content     string `json:"content"`
}

type member struct {
	DisplayName string `json:"displayName"`
	UserID      string `json:"userId"`
	Email       string `json:"email"`
}

type messagePreview struct {
	ID              string       `json:"id"`
	CreatedDateTime time.Time    `json:"createdDateTime"`
	IsDeleted       bool         `json:"isDeleted"`
	MessageType     string       `json:"messageType"`
	From            *identitySet `json:"from"`
	Body            itemBody     `json:"body"`
}

type chat struct {
	ID        string `json:"id"`
	Topic     string `json:"topic"`
	ChatType  string `json:"chatType"` // oneOnOne, group, meeting
	Viewpoint struct {
		IsHidden                bool      `json:"isHidden"`
		LastMessageReadDateTime time.Time `json:"lastMessageReadDateTime"`
	} `json:"viewpoint"`
	Members            []member        `json:"members"`
	LastMessagePreview *messagePreview `json:"lastMessagePreview"`
}

type attachment struct {
	ID          string `json:"id"`
	ContentType string `json:"contentType"`
	Name        string `json:"name"`
	Content     string `json:"content"`
}

type reaction struct {
	ReactionType string `json:"reactionType"`
	User         *struct {
		User *identity `json:"user"`
	} `json:"user"`
}

type chatMessage struct {
	ID                   string       `json:"id"`
	MessageType          string       `json:"messageType"` // message, systemEventMessage, ...
	CreatedDateTime      time.Time    `json:"createdDateTime"`
	LastModifiedDateTime time.Time    `json:"lastModifiedDateTime"`
	LastEditedDateTime   *time.Time   `json:"lastEditedDateTime"`
	DeletedDateTime      *time.Time   `json:"deletedDateTime"`
	From                 *identitySet `json:"from"`
	Body                 itemBody     `json:"body"`
	Attachments          []attachment `json:"attachments"`
	Reactions            []reaction   `json:"reactions"`
}
