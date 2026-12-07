package mail

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

const (
	maxFolderBytes = 512
	maxFolderCount = 100
	maxHeaderBytes = 16 << 10
	maxPageSize    = 25
)

type messageKey struct {
	Scope    string   `json:"a"`
	Folder   string   `json:"f"`
	Validity uint32   `json:"v"`
	UID      imap.UID `json:"u"`
}

func accountScope(account Account) string {
	identity, _ := json.Marshal([]any{account.ID, account.IMAP.Host, account.IMAP.Port, account.IMAP.Username, account.Address})
	hash := sha256.Sum256(identity)
	return base64.RawURLEncoding.EncodeToString(hash[:16])
}

func (key messageKey) encode() string {
	data, _ := json.Marshal(key)
	return "v1." + base64.RawURLEncoding.EncodeToString(data)
}

func decodeKey(id string, account Account) (messageKey, error) {
	var key messageKey
	value, ok := strings.CutPrefix(id, "v1.")
	if !ok || len(value) > 5000 {
		return key, safe("invalid message ID or cursor")
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || json.Unmarshal(data, &key) != nil || key.UID == 0 || key.Validity == 0 || !validFolder(key.Folder) {
		return messageKey{}, safe("invalid message ID or cursor")
	}
	if key.Scope != accountScope(account) {
		return messageKey{}, safe("message ID or cursor belongs to a different account")
	}
	return key, nil
}

func validFolder(folder string) bool {
	return folder != "" && len(folder) <= maxFolderBytes && utf8.ValidString(folder) && !strings.ContainsFunc(folder, unicode.IsControl)
}

func canonicalFolder(folder string) string {
	if strings.EqualFold(folder, "INBOX") {
		return "INBOX"
	}
	return folder
}

func selectFolder(ctx context.Context, client *imapclient.Client, folder string, readOnly bool) (*imap.SelectData, error) {
	if !validFolder(folder) {
		return nil, safe("invalid mailbox name")
	}
	selection, err := client.Select(folder, &imap.SelectOptions{ReadOnly: readOnly}).Wait()
	if err != nil {
		return nil, stage(ctx, "IMAP mailbox selection failed", err)
	}
	if selection.UIDValidity == 0 {
		return nil, safe("IMAP mailbox did not supply UIDVALIDITY")
	}
	return selection, nil
}

func (s Service) selectKey(ctx context.Context, account Account, key messageKey, readOnly bool) (*imapclient.Client, func(), error) {
	client, closeClient, err := s.imapConnect(ctx, account.IMAP)
	if err != nil {
		return nil, nil, err
	}
	selection, err := selectFolder(ctx, client, key.Folder, readOnly)
	if err == nil && selection.UIDValidity != key.Validity {
		err = safe("stale message ID or cursor; search the mailbox again")
	}
	if err != nil {
		closeClient()
		return nil, nil, err
	}
	return client, closeClient, nil
}

func (s Service) Folders(ctx context.Context, account Account) (FoldersResult, error) {
	client, closeClient, err := s.imapConnect(ctx, account.IMAP)
	if err != nil {
		return FoldersResult{}, err
	}
	defer closeClient()
	return listFolders(ctx, client, account)
}

func listFolders(ctx context.Context, client *imapclient.Client, account Account) (FoldersResult, error) {
	options := &imap.ListOptions{ReturnSpecialUse: client.Caps().Has(imap.CapSpecialUse)}
	cmd := client.List("", "*", options)
	result := FoldersResult{Folders: make([]Folder, 0)}
	for data := cmd.Next(); data != nil; data = cmd.Next() {
		if !validFolder(data.Mailbox) || hasFold(data.Attrs, imap.MailboxAttrNoSelect) || hasFold(data.Attrs, imap.MailboxAttrNonExistent) {
			continue
		}
		if len(result.Folders) == maxFolderCount {
			result.Truncated = true
			continue
		}
		role := ""
		switch {
		case canonicalFolder(data.Mailbox) == "INBOX":
			role = "inbox"
		case data.Mailbox == account.DraftsFolder:
			role = "drafts"
		case data.Mailbox == account.SentFolder:
			role = "sent"
		default:
			for _, attr := range data.Attrs {
				special := strings.ToLower(string(attr))
				switch special {
				case `\archive`, `\drafts`, `\flagged`, `\junk`, `\sent`, `\trash`, `\all`:
					role = special[1:]
				}
			}
		}
		result.Folders = append(result.Folders, Folder{Name: data.Mailbox, Role: role})
	}
	if err := cmd.Close(); err != nil {
		return FoldersResult{}, stage(ctx, "IMAP folder listing failed", err)
	}
	return result, nil
}

func (s Service) Search(ctx context.Context, account Account, request SearchRequest) (SearchResult, error) {
	criteria, err := searchCriteria(request)
	if err != nil {
		return SearchResult{}, err
	}
	limit, err := pageSize(request.Limit, 10, maxPageSize)
	if err != nil {
		return SearchResult{}, err
	}
	folder := canonicalFolder(request.Folder)
	var cursor messageKey
	if request.Cursor != "" {
		cursor, err = decodeKey(request.Cursor, account)
		if err != nil {
			return SearchResult{}, err
		}
		if folder != "" && cursor.Folder != folder {
			return SearchResult{}, safe("cursor belongs to a different mailbox")
		}
		folder = cursor.Folder
		if cursor.UID < 2 {
			return SearchResult{}, safe("cursor is already at the end of the mailbox")
		}
		criteria.UID = []imap.UIDSet{{{Start: 1, Stop: cursor.UID - 1}}}
	}
	if folder == "" {
		folder = "INBOX"
	}
	client, closeClient, err := s.imapConnect(ctx, account.IMAP)
	if err != nil {
		return SearchResult{}, err
	}
	defer closeClient()
	selection, err := selectFolder(ctx, client, folder, true)
	if err != nil {
		return SearchResult{}, err
	}
	if cursor.Validity != 0 && selection.UIDValidity != cursor.Validity {
		return SearchResult{}, safe("stale cursor; search the mailbox again")
	}
	uids, err := searchUIDs(ctx, client, criteria, limit+1)
	if err != nil {
		return SearchResult{}, err
	}
	key := messageKey{Scope: accountScope(account), Folder: folder, Validity: selection.UIDValidity}
	var nextCursor string
	if len(uids) > limit {
		uids = uids[:limit]
		key.UID = uids[limit-1]
		nextCursor = key.encode()
	}
	messages, err := fetchSummaries(ctx, client, key, uids)
	return SearchResult{Messages: messages, NextCursor: nextCursor}, err
}

func searchCriteria(request SearchRequest) (*imap.SearchCriteria, error) {
	criteria := &imap.SearchCriteria{}
	for _, field := range []imap.SearchCriteriaHeaderField{
		{Key: "From", Value: request.From},
		{Key: "To", Value: request.To},
		{Key: "Subject", Value: request.Subject},
	} {
		if field.Value == "" {
			continue
		}
		if len(field.Value) > 512 || strings.ContainsFunc(field.Value, unicode.IsControl) {
			return nil, safe("invalid search criterion")
		}
		criteria.Header = append(criteria.Header, field)
	}
	if request.Text != "" {
		if len(request.Text) > 512 || strings.ContainsFunc(request.Text, unicode.IsControl) {
			return nil, safe("invalid search criterion")
		}
		criteria.Text = []string{request.Text}
	}
	for _, date := range []struct {
		value string
		out   *time.Time
	}{{request.Since, &criteria.Since}, {request.Before, &criteria.Before}} {
		if date.value != "" {
			parsed, err := time.Parse(time.DateOnly, date.value)
			if err != nil {
				return nil, safe("search dates must use YYYY-MM-DD")
			}
			*date.out = parsed
		}
	}
	if !criteria.Since.IsZero() && !criteria.Before.IsZero() && !criteria.Since.Before(criteria.Before) {
		return nil, safe("since must be earlier than before")
	}
	if request.Unread {
		criteria.NotFlag = []imap.Flag{imap.FlagSeen}
	}
	return criteria, nil
}

func pageSize(size, fallback, ceiling int) (int, error) {
	if size == 0 {
		return fallback, nil
	}
	if size < 0 || size > ceiling {
		return 0, safe("page size is outside the supported range")
	}
	return size, nil
}

func searchUIDs(ctx context.Context, client *imapclient.Client, criteria *imap.SearchCriteria, limit int) ([]imap.UID, error) {
	var options *imap.SearchOptions
	if client.Caps().Has(imap.CapESearch) {
		options = &imap.SearchOptions{ReturnAll: true}
	}
	data, err := client.UIDSearch(criteria, options).Wait()
	if err != nil {
		return nil, stage(ctx, "IMAP search failed", err)
	}
	set, _ := data.All.(imap.UIDSet)
	if set.Dynamic() {
		return nil, safe("IMAP returned an invalid search result")
	}
	return newestUIDs(set, limit), nil
}

// Iterate compressed ranges without expanding the full search result.
func newestUIDs(set imap.UIDSet, limit int) []imap.UID {
	result := make([]imap.UID, 0, limit)
	for i := len(set) - 1; i >= 0 && len(result) < limit; i-- {
		r := set[i]
		for uid := r.Stop; uid >= r.Start && uid != 0 && len(result) < limit; uid-- {
			result = append(result, uid)
		}
	}
	return result
}

func fetchSummaries(ctx context.Context, client *imapclient.Client, key messageKey, uids []imap.UID) ([]Summary, error) {
	result := make([]Summary, 0, len(uids))
	if len(uids) == 0 {
		return result, nil
	}
	set := imap.UIDSetNum(uids...)
	rows, err := client.Fetch(set, &imap.FetchOptions{UID: true, Envelope: true, Flags: true}).Collect()
	if err != nil {
		return nil, stage(ctx, "IMAP metadata fetch failed", err)
	}
	key.UID = 0
	slices.SortFunc(rows, func(left, right *imapclient.FetchMessageBuffer) int { return cmp.Compare(right.UID, left.UID) })
	for _, row := range rows {
		if row.UID != 0 && row.UID != key.UID && set.Contains(row.UID) {
			key.UID = row.UID
			result = append(result, summarize(key, row))
		}
	}
	return result, nil
}

func hasFold[T ~string](list []T, target T) bool {
	return slices.ContainsFunc(list, func(value T) bool {
		return strings.EqualFold(string(value), string(target))
	})
}

func summarize(key messageKey, row *imapclient.FetchMessageBuffer) Summary {
	out := Summary{
		ID:      key.encode(),
		Unread:  !hasFold(row.Flags, imap.FlagSeen),
		Flagged: hasFold(row.Flags, imap.FlagFlagged),
	}
	if row.Envelope != nil {
		out.Subject, out.Truncated = clip(row.Envelope.Subject, 360)
		var shortened bool
		out.From, shortened = displayAddresses(row.Envelope.From, 3)
		out.Truncated = out.Truncated || shortened
		out.Date = row.Envelope.Date
	}
	return out
}

func displayAddresses(list []imap.Address, limit int) ([]string, bool) {
	var result []string
	shortened := false
	for _, address := range list {
		if address.Addr() == "" {
			continue
		}
		if len(result) >= limit {
			return result, true
		}
		value := address.Addr()
		if address.Name != "" {
			value = address.Name + " <" + address.Addr() + ">"
		}
		value, truncated := clip(value, 180)
		shortened = shortened || truncated
		result = append(result, value)
	}
	return result, shortened
}

func clip(value string, length int) (string, bool) {
	value = strings.ToValidUTF8(value, "�")
	if len(value) <= length {
		return value, false
	}
	for length > 0 && !utf8.RuneStart(value[length]) {
		length--
	}
	return value[:length], true
}

func fetchOne(ctx context.Context, client *imapclient.Client, uid imap.UID, section *imap.FetchItemBodySection) (*imapclient.FetchMessageBuffer, error) {
	opts := &imap.FetchOptions{UID: true, Envelope: true, Flags: true}
	if section != nil {
		opts.BodySection = []*imap.FetchItemBodySection{section}
		opts.RFC822Size = section.Specifier == imap.PartSpecifierNone
	}
	rows, err := client.Fetch(imap.UIDSetNum(uid), opts).Collect()
	if err != nil {
		return nil, stage(ctx, "IMAP message fetch failed", err)
	}
	for _, row := range rows {
		if row.UID == uid {
			return row, nil
		}
	}
	return nil, safe("message no longer exists in this mailbox")
}

func (s Service) Update(ctx context.Context, account Account, request UpdateRequest) (UpdateResult, error) {
	key, err := decodeKey(request.ID, account)
	if err != nil {
		return UpdateResult{}, err
	}
	if request.Read == nil && request.Flagged == nil && request.MoveTo == "" {
		return UpdateResult{}, safe("supply a flag change or destination mailbox")
	}
	destination := canonicalFolder(request.MoveTo)
	if destination != "" && (!validFolder(destination) || destination == key.Folder) {
		return UpdateResult{}, safe("invalid move destination")
	}
	client, closeClient, err := s.selectKey(ctx, account, key, false)
	if err != nil {
		return UpdateResult{}, err
	}
	defer closeClient()
	// The SDK emulates unsupported MOVE using EXPUNGE. Only native MOVE is safe here.
	if destination != "" && !client.Caps().Has(imap.CapMove) {
		return UpdateResult{}, safe("this IMAP server does not support native MOVE")
	}
	if _, err := fetchOne(ctx, client, key.UID, nil); err != nil {
		return UpdateResult{}, err
	}
	var add, remove []imap.Flag
	for _, change := range []struct {
		value *bool
		flag  imap.Flag
	}{{request.Read, imap.FlagSeen}, {request.Flagged, imap.FlagFlagged}} {
		if change.value != nil && *change.value {
			add = append(add, change.flag)
		} else if change.value != nil {
			remove = append(remove, change.flag)
		}
	}
	set := imap.UIDSetNum(key.UID)
	changed := false
	for _, op := range []imap.StoreFlags{{Op: imap.StoreFlagsAdd, Flags: add}, {Op: imap.StoreFlagsDel, Flags: remove}} {
		if len(op.Flags) == 0 {
			continue
		}
		op.Silent = true
		if err := client.Store(set, &op, nil).Close(); err != nil {
			if changed {
				return UpdateResult{Status: "partially_updated", ID: request.ID}, nil
			}
			return UpdateResult{}, stage(ctx, "IMAP flag update failed; check the current message state", err)
		}
		changed = true
	}
	if destination == "" {
		return UpdateResult{Status: "updated", ID: request.ID}, nil
	}
	moved, err := client.Move(set, destination).Wait()
	if err != nil {
		if changed {
			return UpdateResult{Status: "flags_updated_move_unconfirmed"}, nil
		}
		return UpdateResult{}, stage(ctx, "IMAP move unconfirmed; check both mailboxes", err)
	}
	result := UpdateResult{Status: "moved"}
	if uids, ok := moved.DestUIDs.(imap.UIDSet); ok && moved.UIDValidity != 0 && !uids.Dynamic() {
		if dest := newestUIDs(uids, 2); len(dest) == 1 {
			result.ID = (messageKey{Scope: key.Scope, Folder: destination, Validity: moved.UIDValidity, UID: dest[0]}).encode()
		}
	}
	return result, nil
}
