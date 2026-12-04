//go:build unit

package repository

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestTruncateModerationAccountSearch_KeepsValidUTF8(t *testing.T) {
	// 99 个 ASCII + 多字节汉字：按字节截到 100 会切出半个字符，PG 报 invalid byte sequence。
	raw := strings.Repeat("a", 99) + "账户名称"
	got := truncateModerationAccountSearch(raw)
	require.True(t, utf8.ValidString(got))
	require.Equal(t, strings.Repeat("a", 99)+"账", got)

	require.Equal(t, "ab", truncateModerationAccountSearch("  a\xffb  "))
	require.Equal(t, "账户", truncateModerationAccountSearch("账户"))
}

func TestModerationAccountCandidatesRestrictTypesAndKeepGroupScope(t *testing.T) {
	for _, grouped := range []bool{false, true} {
		name := "all groups"
		if grouped {
			name = "exact ID within selected group"
		}
		t.Run(name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			defer func() { _ = db.Close() }()
			pattern := `(?s)WHERE a.deleted_at IS NULL AND a.type IN \('oauth', 'setup-token'\)`
			filter := service.ContentModerationAccountSearchFilter{AllGroups: !grouped}
			if grouped {
				filter.GroupIDs, filter.Search = []int64{9}, "#7"
				pattern += ` AND EXISTS .*ag.group_id = ANY\(\$1\)\) AND \(a.id = \$3 OR a.name ILIKE \$2 ESCAPE.*\).*ORDER BY CASE WHEN a.id = \$4.*LIMIT \$5`
			} else {
				pattern += `.*ORDER BY a.name ASC, a.id ASC.*LIMIT \$1`
			}
			expected := mock.ExpectQuery(pattern)
			if grouped {
				expected.WithArgs("{9}", "%#7%", int64(7), int64(7), 20)
			} else {
				expected.WithArgs(20)
			}
			expected.WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "type"}).
				AddRow(7, "oauth", service.PlatformOpenAI, service.AccountTypeOAuth).
				AddRow(8, "setup", service.PlatformAnthropic, service.AccountTypeSetupToken))
			items, err := (&contentModerationRepository{db: db}).SearchModerationAccounts(context.Background(), filter)
			require.NoError(t, err)
			require.Len(t, items, 2)
			require.Equal(t, service.AccountTypeOAuth, items[0].Type)
			require.Equal(t, service.AccountTypeSetupToken, items[1].Type)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestModerationAccountIdentityLookupPreservesCurrentAPIKeyType(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	mock.ExpectQuery(`SELECT a.id, a.name, a.platform, a.type
FROM accounts a
WHERE a.deleted_at IS NULL AND a.id = ANY($1)`).WithArgs("{7,8}").
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "type"}).AddRow(8, "mutated", service.PlatformOpenAI, service.AccountTypeAPIKey))
	items, err := (&contentModerationRepository{db: db}).ListModerationAccountsByIDs(context.Background(), []int64{7, 8})
	require.NoError(t, err)
	require.Equal(t, []service.ContentModerationExcludedAccount{{ID: 8, Name: "mutated", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey}}, items)
	require.NoError(t, mock.ExpectationsWereMet())
}
