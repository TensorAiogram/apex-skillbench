package skills

// Limits applied while loading Skill directories. They bound resource use on
// untrusted input and keep Skills portable across machines.

// MaxNameLength is the maximum length in bytes of the name field.
const MaxNameLength = 64

// MaxDescriptionLength is the maximum length in characters of the description field.
const MaxDescriptionLength = 1024

// MaxCompatibilityLength is the maximum length in characters of the compatibility field.
const MaxCompatibilityLength = 500

// RecommendedMaxBodyLines is the SKILL.md body length above which a warning is issued.
const RecommendedMaxBodyLines = 500

// MaxSkillFileBytes is the maximum size in bytes of SKILL.md.
const MaxSkillFileBytes = 256 << 10

// MaxFileBytes is the maximum size in bytes of any other regular file in a Skill directory.
const MaxFileBytes = 5 << 20

// MaxFiles is the maximum number of file and symlink entries in a Skill directory.
const MaxFiles = 500

// MaxDepth is the maximum number of path segments of any entry below the Skill root.
const MaxDepth = 8
