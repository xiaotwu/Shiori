package model

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/xiaotwu/shiori/server/internal/config"
	"github.com/xiaotwu/shiori/server/internal/db"
)

// instanceDatabase migrates a disposable schema and points the pool at it.
func instanceDatabase(t *testing.T) context.Context {
	t.Helper()
	dsn := config.Env("SHIORI_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set SHIORI_TEST_DATABASE_URL to run the PostgreSQL integration test")
	}
	scoped, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "shiori_instance_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		if _, err := admin.Exec(cleanup, "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
		_ = admin.Close(cleanup)
	})
	params := scoped.Query()
	params.Set("search_path", schema)
	scoped.RawQuery = params.Encode()
	if err := db.InitContext(ctx, scoped.String()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err := db.MigrateContext(ctx); err != nil {
		t.Fatal(err)
	}
	return ctx
}

func TestFirstAccountBecomesTheOnlyAdmin(t *testing.T) {
	ctx := instanceDatabase(t)
	status, err := GetInstanceStatus(ctx)
	if err != nil || !status.SetupRequired || status.Registration != RegistrationOpen {
		t.Fatalf("fresh instance status %+v %v", status, err)
	}

	// Several people racing for the first account: exactly one becomes admin.
	const racers = 6
	users := make([]*User, racers)
	var wait sync.WaitGroup
	for i := range racers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			user, err := RegisterUser(ctx, uuid.NewString()+"@example.test", "integration-test", "Racer", "")
			if err != nil {
				t.Error(err)
			}
			users[i] = user
		}()
	}
	wait.Wait()
	admins := 0
	for _, user := range users {
		if user == nil {
			continue
		}
		if admin, err := IsInstanceAdmin(ctx, user.ID); err != nil {
			t.Fatal(err)
		} else if admin {
			admins++
		}
	}
	if admins != 1 {
		t.Fatalf("%d administrators after the first sign-ups, want 1", admins)
	}
	if status, _ := GetInstanceStatus(ctx); status.SetupRequired {
		t.Fatal("setup still required after accounts exist")
	}
}

func TestInviteOnlyRegistration(t *testing.T) {
	ctx := instanceDatabase(t)
	owner, err := RegisterUser(ctx, "owner@example.test", "integration-test", "Owner", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := SetRegistration(ctx, "closed"); !errors.Is(err, ErrInvalidSetting) {
		t.Fatalf("accepted an unknown registration mode: %v", err)
	}
	if err := SetRegistration(ctx, RegistrationInvite); err != nil {
		t.Fatal(err)
	}
	if _, err := RegisterUser(ctx, "stranger@example.test", "integration-test", "Stranger", ""); !errors.Is(err, ErrRegistrationClosed) {
		t.Fatalf("stranger signed up without an invitation: %v", err)
	}

	team, err := CreateOrganization(ctx, owner.ID, "Pilot team")
	if err != nil {
		t.Fatal(err)
	}
	invite, err := CreateTeamInvitation(ctx, team.ID, owner.ID, "invited@example.test", "member")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RegisterUser(ctx, "someone-else@example.test", "integration-test", "Else", invite.Token); !errors.Is(err, ErrRegistrationClosed) {
		t.Fatalf("an invitation for another email let someone sign up: %v", err)
	}
	if _, err := RegisterUser(ctx, "invited@example.test", "integration-test", "Invited", "not-a-token"); !errors.Is(err, ErrRegistrationClosed) {
		t.Fatalf("a malformed token let someone sign up: %v", err)
	}
	invited, err := RegisterUser(ctx, "invited@example.test", "integration-test", "Invited", invite.Token)
	if err != nil {
		t.Fatalf("invited person could not sign up: %v", err)
	}
	if admin, _ := IsInstanceAdmin(ctx, invited.ID); admin {
		t.Fatal("an invited account became an administrator")
	}
}

func TestLastAdminCannotBeRemoved(t *testing.T) {
	ctx := instanceDatabase(t)
	first, err := RegisterUser(ctx, "first@example.test", "integration-test", "First", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := RegisterUser(ctx, "second@example.test", "integration-test", "Second", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := SetInstanceAdmin(ctx, first.ID, false); !errors.Is(err, ErrLastInstanceAdmin) {
		t.Fatalf("removed the last administrator: %v", err)
	}
	if err := GrantInstanceAdminByEmail(ctx, " SECOND@example.test "); err != nil {
		t.Fatal(err)
	}
	if err := SetInstanceAdmin(ctx, first.ID, false); err != nil {
		t.Fatalf("could not step down with another administrator present: %v", err)
	}
	members, err := ListInstanceMembers(ctx)
	if err != nil || len(members) != 2 || members[0].InstanceAdmin || !members[1].InstanceAdmin || members[1].ID != second.ID {
		t.Fatalf("members %+v %v", members, err)
	}
	if err := SetInstanceAdmin(ctx, uuid.New(), true); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("granted a missing user: %v", err)
	}
}
