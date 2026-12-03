package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/xiaotwu/shiori/server/internal/db"
	"golang.org/x/crypto/bcrypt"
)

// Registration modes. "invite" lets only people holding a pending team or
// file invitation for their own email create an account.
const (
	RegistrationOpen   = "open"
	RegistrationInvite = "invite"
)

var (
	ErrRegistrationClosed = errors.New("registration requires an invitation")
	ErrLastInstanceAdmin  = errors.New("an instance needs at least one administrator")
	ErrInvalidSetting     = errors.New("invalid instance setting")
)

// InstanceStatus is what the sign-in page needs before anyone signs in.
type InstanceStatus struct {
	SetupRequired bool   `json:"setupRequired"`
	Registration  string `json:"registration"`
}

func GetInstanceStatus(ctx context.Context) (InstanceStatus, error) {
	var status InstanceStatus
	err := db.Pool().QueryRow(ctx, `
		SELECT NOT EXISTS (SELECT 1 FROM users), registration FROM shiori_instance
	`).Scan(&status.SetupRequired, &status.Registration)
	return status, err
}

// RegisterUser creates an account. The first account on an empty instance
// becomes its administrator. In invite mode the caller must present a pending
// invitation addressed to the same email. The instance row lock serializes
// sign-ups, so two people racing for the first account cannot both win.
func RegisterUser(ctx context.Context, email, password, displayName, invitation string) (*User, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	colors := []string{"#ef4444", "#f59e0b", "#10b981", "#3b82f6", "#8b5cf6", "#ec4899", "#14b8a6", "#f97316"}
	avatarColor := colors[time.Now().UnixNano()%int64(len(colors))]

	user := &User{}
	err = pgx.BeginFunc(ctx, db.Pool(), func(tx pgx.Tx) error {
		// Lock first, then look: under READ COMMITTED the next statement takes
		// a fresh snapshot, so it sees accounts committed while we waited.
		var registration string
		if err := tx.QueryRow(ctx, `SELECT registration FROM shiori_instance FOR UPDATE`).Scan(&registration); err != nil {
			return err
		}
		var empty, exists bool
		if err := tx.QueryRow(ctx, `
			SELECT NOT EXISTS (SELECT 1 FROM users), EXISTS (SELECT 1 FROM users WHERE email = $1)
		`, email).Scan(&empty, &exists); err != nil {
			return err
		}
		if exists {
			return ErrEmailExists
		}
		if !empty && registration == RegistrationInvite {
			invited, err := hasPendingInvitation(ctx, tx, email, invitation)
			if err != nil {
				return err
			}
			if !invited {
				return ErrRegistrationClosed
			}
		}
		return tx.QueryRow(ctx, `
			INSERT INTO users (email, password_hash, display_name, avatar_color, instance_admin)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, email, display_name, avatar_color, created_at, updated_at
		`, email, string(hash), displayName, avatarColor, empty).Scan(
			&user.ID, &user.Email, &user.DisplayName, &user.AvatarColor, &user.CreatedAt, &user.UpdatedAt,
		)
	})
	if err != nil {
		return nil, err
	}
	return user, nil
}

func hasPendingInvitation(ctx context.Context, tx pgx.Tx, email, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	digest, err := shareTokenHash(token)
	if err != nil {
		return false, nil
	}
	var invited bool
	err = tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM team_invitations
			WHERE token_hash = $1 AND email = $2 AND accepted_at IS NULL AND revoked_at IS NULL
				AND expires_at > statement_timestamp()
		) OR EXISTS (
			SELECT 1 FROM board_share_invitations
			WHERE token_hash = $1 AND email = $2 AND accepted_at IS NULL AND revoked_at IS NULL
				AND expires_at > statement_timestamp()
		)
	`, digest[:], email).Scan(&invited)
	return invited, err
}

func IsInstanceAdmin(ctx context.Context, userID uuid.UUID) (bool, error) {
	var admin bool
	err := db.Pool().QueryRow(ctx, `SELECT instance_admin FROM users WHERE id = $1`, userID).Scan(&admin)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return admin, err
}

func SetRegistration(ctx context.Context, mode string) error {
	if mode != RegistrationOpen && mode != RegistrationInvite {
		return ErrInvalidSetting
	}
	_, err := db.Pool().Exec(ctx, `UPDATE shiori_instance SET registration = $1, updated_at = statement_timestamp()`, mode)
	return err
}

// InstanceMember is one account as administrators see it.
type InstanceMember struct {
	ID            uuid.UUID `json:"id"`
	Email         string    `json:"email"`
	DisplayName   string    `json:"displayName"`
	InstanceAdmin bool      `json:"instanceAdmin"`
	CreatedAt     time.Time `json:"createdAt"`
}

func ListInstanceMembers(ctx context.Context) ([]InstanceMember, error) {
	rows, err := db.Pool().Query(ctx, `
		SELECT id, email, display_name, instance_admin, created_at FROM users ORDER BY created_at
	`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (InstanceMember, error) {
		var member InstanceMember
		err := row.Scan(&member.ID, &member.Email, &member.DisplayName, &member.InstanceAdmin, &member.CreatedAt)
		return member, err
	})
}

// SetInstanceAdmin grants or removes the administrator role. Removing the
// last administrator is refused, so the instance never locks itself out.
func SetInstanceAdmin(ctx context.Context, userID uuid.UUID, admin bool) error {
	return pgx.BeginFunc(ctx, db.Pool(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM shiori_instance FOR UPDATE`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE users SET instance_admin = $2 WHERE id = $1`, userID, admin)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrUserNotFound
		}
		var remaining int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE instance_admin`).Scan(&remaining); err != nil {
			return err
		}
		if remaining == 0 {
			return ErrLastInstanceAdmin
		}
		return nil
	})
}

// GrantInstanceAdminByEmail is the command-line way in for an instance that
// existed before administrators did.
func GrantInstanceAdminByEmail(ctx context.Context, email string) error {
	tag, err := db.Pool().Exec(ctx, `UPDATE users SET instance_admin = TRUE WHERE email = $1`,
		strings.ToLower(strings.TrimSpace(email)))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrUserNotFound
	}
	return nil
}
