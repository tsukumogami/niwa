package launchplan

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/tsukumogami/niwa/internal/config"
)

// The lineage attribute names, in the order niwa writes them. They are fixed:
// other tools read them by name, so a rename here breaks every reader
// silently. AttributeNames pins the order and a test pins the list.
//
// The two authority attributes carry the dispatch's resolved level and grant
// as observability only; the authority record in the instance is what any
// reader that decides something reads.
const (
	AttrDispatchID      = "niwa.dispatch.id"
	AttrDispatchSlug    = "niwa.dispatch.slug"
	AttrParentSessionID = "niwa.parent.session.id"
	AttrRequestedSkill  = "niwa.requested.skill"
	AttrBriefID         = "niwa.brief.id"
	AttrWorkspace       = "niwa.workspace"
	AttrAuthorityLevel  = "niwa.authority.level"
	AttrAuthorityGrant  = "niwa.authority.grant"
	AttrDispatchPurpose = "niwa.dispatch.purpose"
	AttrHostName        = "niwa.host.name"
)

var AttributeNames = []string{
	AttrDispatchID,
	AttrDispatchSlug,
	AttrParentSessionID,
	AttrRequestedSkill,
	AttrBriefID,
	AttrWorkspace,
	AttrAuthorityLevel,
	AttrAuthorityGrant,
	AttrDispatchPurpose,
	AttrHostName,
}

// attributeValuePattern is the alphabet every niwa value must fit. It leaves out
// the characters that would split or corrupt the list (',', '=', '%', spaces,
// quotes), so no value niwa writes can add an attribute or break the ones
// beside it. A value outside it is dropped, not truncated or encoded.
var attributeValuePattern = regexp.MustCompile(`^[A-Za-z0-9._:/@-]{1,128}$`)

// AttributeInputs are the values before validation. An empty field means the
// value doesn't exist for this dispatch, and its attribute is left out.
type AttributeInputs struct {
	DispatchID      string
	Slug            string
	ParentSessionID string
	RequestedSkill  string
	BriefID         string
	Workspace       string
	// AuthorityLevel is the resolved level's name. AuthorityGrant is the
	// granted authorities joined with "/" (a comma would split the list), or
	// "none" (see grantAttribute).
	AuthorityLevel string
	AuthorityGrant string
	// Purpose is the purpose the dispatch's lineage entry records, "" when
	// it records none.
	Purpose string
	// HostName is the program that holds the session. No dispatch has one.
	HostName string
}

// AttributeEntries renders the inputs as `key=value` entries in the fixed order.
// An empty value is left out. A value outside attributeValuePattern is left out
// too, and warn gets one line naming the attribute -- never the value, which
// may be input the developer didn't mean to publish.
func AttributeEntries(in AttributeInputs, warn io.Writer) []string {
	values := map[string]string{
		AttrDispatchID:      in.DispatchID,
		AttrDispatchSlug:    in.Slug,
		AttrParentSessionID: in.ParentSessionID,
		AttrRequestedSkill:  in.RequestedSkill,
		AttrBriefID:         in.BriefID,
		AttrWorkspace:       in.Workspace,
		AttrAuthorityLevel:  in.AuthorityLevel,
		AttrAuthorityGrant:  in.AuthorityGrant,
		AttrDispatchPurpose: in.Purpose,
		AttrHostName:        in.HostName,
	}
	entries := make([]string, 0, len(AttributeNames))
	for _, name := range AttributeNames {
		v := values[name]
		if v == "" {
			continue
		}
		if !attributeValuePattern.MatchString(v) {
			fmt.Fprintf(warn, "niwa dispatch: %s left out: its value doesn't fit the attribute alphabet\n", name)
			continue
		}
		entries = append(entries, name+"="+v)
	}
	return entries
}

// AttributeSlug is the dispatch slug as an attribute value. The instance slug
// separates words with '_', which the attribute alphabet leaves out, so each
// '_' is written as '-'. The slug has no '-' of its own (provision.Slug
// collapses every other character to '_'), so the mapping is one-to-one.
func AttributeSlug(slug string) string {
	return strings.ReplaceAll(slug, "_", "-")
}

// AttributeWorkspace is the workspace attribute's value: the name in the
// workspace's own configuration, the same for every instance and every
// machine -- not the instance's directory name, and not a local alias a
// workspace was initialized under, which only names the instance directories.
// A configuration that couldn't be read leaves the attribute out, and warn
// says so.
func AttributeWorkspace(cfg *config.WorkspaceConfig, warn io.Writer) string {
	if cfg == nil {
		fmt.Fprintf(warn, "niwa dispatch: %s left out: the workspace configuration couldn't be read\n", AttrWorkspace)
		return ""
	}
	return cfg.Workspace.Name
}

// BriefDigest is a brief's content identity: never its path or file name.
func BriefDigest(content []byte) string {
	sum := sha256.Sum256(content)
	return "sha256:" + hex.EncodeToString(sum[:])
}
