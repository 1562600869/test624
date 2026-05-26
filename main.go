package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type Member struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	SortOrder int    `json:"sort_order"`
	CreatedAt string `json:"created_at"`
}

type DutyHistory struct {
	ID        int    `json:"id"`
	MemberID  int    `json:"member_id"`
	MemberName string `json:"member_name"`
	DutyDate  string `json:"duty_date"`
	IsSkipped bool   `json:"is_skipped"`
	CreatedAt string `json:"created_at"`
}

type TodayDuty struct {
	MemberID   int    `json:"member_id"`
	MemberName string `json:"member_name"`
	DutyDate   string `json:"duty_date"`
}

var db *sql.DB

func main() {
	var err error
	db, err = sql.Open("sqlite3", "./duty.db")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	initDB()

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "./static/index.html")
	})
	http.HandleFunc("/api/members", membersHandler)
	http.HandleFunc("/api/members/delete", deleteMemberHandler)
	http.HandleFunc("/api/members/reorder", reorderMembersHandler)
	http.HandleFunc("/api/today", todayDutyHandler)
	http.HandleFunc("/api/skip", skipDutyHandler)
	http.HandleFunc("/api/history", historyHandler)

	fmt.Println("Server starting on http://localhost:8080")
	log.Fatal(http.ListenAndServe(":8080", nil))
}

func initDB() {
	createMemberTable := `
	CREATE TABLE IF NOT EXISTS members (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		sort_order INTEGER DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`

	createHistoryTable := `
	CREATE TABLE IF NOT EXISTS duty_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		member_id INTEGER NOT NULL,
		duty_date DATE NOT NULL,
		is_skipped INTEGER DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (member_id) REFERENCES members(id)
	);`

	_, err := db.Exec(createMemberTable)
	if err != nil {
		log.Fatal(err)
	}

	_, err = db.Exec(createHistoryTable)
	if err != nil {
		log.Fatal(err)
	}
}

func enableCORS(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json")
}

func membersHandler(w http.ResponseWriter, r *http.Request) {
	enableCORS(w)

	if r.Method == "GET" {
		rows, err := db.Query("SELECT id, name, sort_order, created_at FROM members ORDER BY sort_order ASC, id ASC")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rows.Close()

		var members []Member
		for rows.Next() {
			var m Member
			err := rows.Scan(&m.ID, &m.Name, &m.SortOrder, &m.CreatedAt)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			members = append(members, m)
		}

		json.NewEncoder(w).Encode(members)
	} else if r.Method == "POST" {
		var m Member
		err := json.NewDecoder(r.Body).Decode(&m)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		var maxOrder int
		db.QueryRow("SELECT COALESCE(MAX(sort_order), 0) FROM members").Scan(&maxOrder)

		result, err := db.Exec("INSERT INTO members (name, sort_order) VALUES (?, ?)", m.Name, maxOrder+1)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		id, _ := result.LastInsertId()
		m.ID = int(id)
		m.SortOrder = maxOrder + 1
		json.NewEncoder(w).Encode(m)
	}
}

func deleteMemberHandler(w http.ResponseWriter, r *http.Request) {
	enableCORS(w)
	if r.Method != "POST" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var data struct {
		ID int `json:"id"`
	}
	err := json.NewDecoder(r.Body).Decode(&data)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	_, err = db.Exec("DELETE FROM members WHERE id = ?", data.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

func reorderMembersHandler(w http.ResponseWriter, r *http.Request) {
	enableCORS(w)
	if r.Method != "POST" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var data struct {
		MemberIDs []int `json:"member_ids"`
	}
	err := json.NewDecoder(r.Body).Decode(&data)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	for i, id := range data.MemberIDs {
		_, err = db.Exec("UPDATE members SET sort_order = ? WHERE id = ?", i+1, id)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	json.NewEncoder(w).Encode(map[string]string{"status": "success"})
}

func todayDutyHandler(w http.ResponseWriter, r *http.Request) {
	enableCORS(w)
	if r.Method != "GET" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	today := time.Now().Format("2006-01-02")

	var historyID int
	var memberID int
	err := db.QueryRow(`
		SELECT dh.id, dh.member_id 
		FROM duty_history dh 
		WHERE dh.duty_date = ? AND dh.is_skipped = 0
	`, today).Scan(&historyID, &memberID)

	if err == sql.ErrNoRows {
		memberID = getNextDutyMember(today)
		if memberID > 0 {
			_, err = db.Exec("INSERT INTO duty_history (member_id, duty_date, is_skipped) VALUES (?, ?, 0)", memberID, today)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
	} else if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if memberID > 0 {
		var memberExists int
		err = db.QueryRow("SELECT COUNT(*) FROM members WHERE id = ?", memberID).Scan(&memberExists)
		if err != nil || memberExists == 0 {
			_, _ = db.Exec("UPDATE duty_history SET is_skipped = 1 WHERE id = ?", historyID)
			memberID = getNextDutyMember(today)
			if memberID > 0 {
				_, err = db.Exec("INSERT INTO duty_history (member_id, duty_date, is_skipped) VALUES (?, ?, 0)", memberID, today)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
			}
		}
	}

	if memberID == 0 {
		json.NewEncoder(w).Encode(map[string]interface{}{"member_id": 0, "member_name": "暂无成员", "duty_date": today})
		return
	}

	var memberName string
	err = db.QueryRow("SELECT name FROM members WHERE id = ?", memberID).Scan(&memberName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"member_id":   memberID,
		"member_name": memberName,
		"duty_date":   today,
	})
}

func getNextDutyMember(today string) int {
	var lastMemberID int
	var lastDate string

	row := db.QueryRow(`
		SELECT dh.member_id, dh.duty_date 
		FROM duty_history dh 
		WHERE dh.is_skipped = 0 
		ORDER BY dh.duty_date DESC, dh.id DESC 
		LIMIT 1
	`)
	err := row.Scan(&lastMemberID, &lastDate)

	rows, err := db.Query("SELECT id FROM members ORDER BY sort_order ASC, id ASC")
	if err != nil {
		return 0
	}
	defer rows.Close()

	var memberIDs []int
	for rows.Next() {
		var id int
		rows.Scan(&id)
		memberIDs = append(memberIDs, id)
	}

	if len(memberIDs) == 0 {
		return 0
	}

	if err == sql.ErrNoRows || lastDate != today {
		if err == sql.ErrNoRows {
			return memberIDs[0]
		}

		found := false
		for _, id := range memberIDs {
			if found {
				return id
			}
			if id == lastMemberID {
				found = true
			}
		}
		return memberIDs[0]
	}

	return lastMemberID
}

func skipDutyHandler(w http.ResponseWriter, r *http.Request) {
	enableCORS(w)
	if r.Method != "POST" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var data struct {
		MemberID int `json:"member_id"`
	}
	err := json.NewDecoder(r.Body).Decode(&data)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	today := time.Now().Format("2006-01-02")

	_, err = db.Exec(`
		UPDATE duty_history 
		SET is_skipped = 1 
		WHERE duty_date = ? AND member_id = ? AND is_skipped = 0
	`, today, data.MemberID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	nextMemberID := getNextDutyMemberAfterSkip(today, data.MemberID)
	if nextMemberID > 0 {
		_, err = db.Exec("INSERT INTO duty_history (member_id, duty_date, is_skipped) VALUES (?, ?, 0)", nextMemberID, today)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	var memberName string
	if nextMemberID > 0 {
		db.QueryRow("SELECT name FROM members WHERE id = ?", nextMemberID).Scan(&memberName)
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"member_id":   nextMemberID,
		"member_name": memberName,
		"duty_date":   today,
	})
}

func getNextDutyMemberAfterSkip(today string, skippedMemberID int) int {
	rows, err := db.Query("SELECT id FROM members ORDER BY sort_order ASC, id ASC")
	if err != nil {
		return 0
	}
	defer rows.Close()

	var memberIDs []int
	for rows.Next() {
		var id int
		rows.Scan(&id)
		memberIDs = append(memberIDs, id)
	}

	if len(memberIDs) == 0 {
		return 0
	}

	if len(memberIDs) == 1 {
		return memberIDs[0]
	}

	found := false
	for _, id := range memberIDs {
		if found {
			return id
		}
		if id == skippedMemberID {
			found = true
		}
	}
	return memberIDs[0]
}

func historyHandler(w http.ResponseWriter, r *http.Request) {
	enableCORS(w)
	if r.Method != "GET" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	limit := 30
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil {
			limit = n
		}
	}

	rows, err := db.Query(`
		SELECT dh.id, dh.member_id, m.name, dh.duty_date, dh.is_skipped, dh.created_at 
		FROM duty_history dh 
		JOIN members m ON dh.member_id = m.id 
		ORDER BY dh.duty_date DESC, dh.id DESC 
		LIMIT ?
	`, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	var history []DutyHistory
	for rows.Next() {
		var h DutyHistory
		var isSkipped int
		err := rows.Scan(&h.ID, &h.MemberID, &h.MemberName, &h.DutyDate, &isSkipped, &h.CreatedAt)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		h.IsSkipped = isSkipped == 1
		history = append(history, h)
	}

	json.NewEncoder(w).Encode(history)
}
