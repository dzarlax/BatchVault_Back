package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"mobile-backend-go/controllers"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

type clientView struct {
	ID        uint   `json:"id"`
	Name      string `json:"name"`
	Surname   string `json:"surname"`
	Telegram  string `json:"telegram"`
	Instagram string `json:"instagram"`
	Phone     string `json:"phone"`
}

func viewClient(c models.Client) clientView {
	return clientView{ID: c.ID, Name: c.Name, Surname: c.Surname, Telegram: c.Telegram, Instagram: c.Instagram, Phone: c.Phone}
}

type findClientsInput struct {
	Query string `json:"query" jsonschema:"part of a name, surname, Telegram, Instagram or phone number; empty lists all clients"`
	Limit int    `json:"limit,omitempty" jsonschema:"maximum number of results, default 20, at most 100"`
}

type findClientsOutput struct {
	Clients []clientView `json:"clients"`
	HasMore bool         `json:"has_more" jsonschema:"true when more clients match than were returned"`
}

func findClients(ctx context.Context, s session, in findClientsInput) (findClientsOutput, error) {
	out := findClientsOutput{Clients: []clientView{}}
	limit, err := pageLimit(in.Limit)
	if err != nil {
		return out, err
	}
	var rows []models.Client
	if err := database.DB.WithContext(ctx).Where("workspace_id = ?", s.actor.WorkspaceID).Order("id").Find(&rows).Error; err != nil {
		return out, err
	}
	// Filtering happens in Go because SQL case folding depends on the database for non-ASCII text.
	matches := clientMatcher(in.Query)
	for _, row := range rows {
		if !matches(row) {
			continue
		}
		if len(out.Clients) == limit {
			out.HasMore = true
			break
		}
		out.Clients = append(out.Clients, viewClient(row))
	}
	return out, nil
}

func clientMatcher(query string) func(models.Client) bool {
	fold := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	text := fold(query)
	handle := strings.TrimPrefix(text, "@")
	digits := controllers.PhoneDigits(query)
	return func(c models.Client) bool {
		if text == "" {
			return true
		}
		if strings.Contains(fold(c.Name+" "+c.Surname), text) || strings.Contains(fold(c.Surname+" "+c.Name), text) {
			return true
		}
		if handle != "" && (strings.Contains(strings.TrimPrefix(fold(c.Telegram), "@"), handle) ||
			strings.Contains(strings.TrimPrefix(fold(c.Instagram), "@"), handle)) {
			return true
		}
		return len(digits) >= 3 && strings.Contains(controllers.PhoneDigits(c.Phone), digits)
	}
}

type createClientInput struct {
	RequestID      string `json:"request_id" jsonschema:"a fresh unique ID for each client you intend to create; reuse it only when retrying that same call"`
	Name           string `json:"name" jsonschema:"first name"`
	Surname        string `json:"surname" jsonschema:"last name"`
	Telegram       string `json:"telegram,omitempty" jsonschema:"Telegram handle"`
	Instagram      string `json:"instagram,omitempty" jsonschema:"Instagram handle"`
	Phone          string `json:"phone,omitempty" jsonschema:"phone number"`
	Address        string `json:"address,omitempty" jsonschema:"delivery address"`
	Source         string `json:"source,omitempty" jsonschema:"how the client found the business"`
	AllowDuplicate bool   `json:"allow_duplicate,omitempty" jsonschema:"create even if a similar client exists; set only after the user confirmed it is a different person"`
}

type createClientOutput struct {
	Client   clientView `json:"client"`
	Replayed bool       `json:"replayed" jsonschema:"true when this request_id had already created the client"`
}

func createClient(_ context.Context, s session, in createClientInput) (createClientOutput, error) {
	var out createClientOutput
	requestID := in.RequestID
	in.RequestID = ""
	for _, field := range []*string{&in.Name, &in.Surname, &in.Telegram, &in.Instagram, &in.Phone, &in.Address, &in.Source} {
		*field = strings.TrimSpace(*field)
	}
	if in.Name == "" || in.Surname == "" {
		return out, invalidArgument("name and surname are required")
	}
	key, err := requestKey("create_client", requestID, in)
	if err != nil {
		return out, err
	}
	client, replayed, err := controllers.CreateClient(s.actor, models.ClientCreateDTO{
		Name: in.Name, Surname: in.Surname, Telegram: in.Telegram, Instagram: in.Instagram,
		Phone: in.Phone, Address: in.Address, Source: in.Source,
	}, !in.AllowDuplicate, key)
	if err != nil {
		return out, err
	}
	return createClientOutput{Client: viewClient(client), Replayed: replayed}, nil
}

func duplicateError(e *controllers.DuplicateClientsError) error {
	candidates := make([]string, len(e.Candidates))
	for i, c := range e.Candidates {
		candidates[i] = fmt.Sprintf("id=%d name=%q surname=%q telegram=%q instagram=%q phone=%q", c.ID, c.Name, c.Surname, c.Telegram, c.Instagram, c.Phone)
	}
	return &toolError{"duplicate_client", fmt.Sprintf("%s: %s. Use an existing ID, or set allow_duplicate=true if this is a different person", e.Error(), strings.Join(candidates, "; "))}
}
