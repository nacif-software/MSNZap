package bridge

// BookField is private WLM address-book metadata. It is never sent to the
// WhatsApp transport or used to change a contact's canonical identity.
type BookField struct{ Contact, Name, Value string }

const bookSchema = `CREATE TABLE IF NOT EXISTS book_fields(contact TEXT NOT NULL,name TEXT NOT NULL,value TEXT NOT NULL,PRIMARY KEY(contact,name)) WITHOUT ROWID;`

func (h *Hub) SaveBookFields(fields []BookField) error {
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO book_fields(contact,name,value) VALUES(?,?,?) ON CONFLICT(contact,name) DO UPDATE SET value=excluded.value`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, f := range fields {
		if _, err = stmt.Exec(f.Contact, f.Name, f.Value); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (h *Hub) BookFields() (map[string]map[string]string, error) {
	rows, err := h.db.Query(`SELECT contact,name,value FROM book_fields`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]string{}
	for rows.Next() {
		var f BookField
		if err := rows.Scan(&f.Contact, &f.Name, &f.Value); err != nil {
			return nil, err
		}
		if out[f.Contact] == nil {
			out[f.Contact] = map[string]string{}
		}
		out[f.Contact][f.Name] = f.Value
	}
	return out, rows.Err()
}
