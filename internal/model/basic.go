package model

// Basic is the only content allowed in the basic outbox and REST responses.
// Scope prevents cross-network matches. ID is a UI alias of a real hash.
type Basic struct {
	Scope     string `json:"scope"`
	ID        string `json:"id"`
	V1        string `json:"v1"`
	V2        string `json:"v2"`
	Name      string `json:"name"`
	TotalSize uint64 `json:"total_size"`
}

func (t Torrent) Basic() Basic {
	id := t.V2
	if id == "" {
		id = t.V1
	}
	return Basic{Scope: t.Scope, ID: id, V1: t.V1, V2: t.V2, Name: t.Name, TotalSize: t.TotalSize}
}
func (b Basic) Torrent() Torrent {
	return Torrent{Scope: b.Scope, ID: b.ID, V1: b.V1, V2: b.V2, Name: b.Name, TotalSize: b.TotalSize}
}
