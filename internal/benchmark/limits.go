package benchmark

// Limits bound resource use on untrusted benchmark files and keep suites
// reviewable. Raising a limit is a deliberate, documented change.

// MaxSuiteFileBytes is the maximum size of suite.yaml.
const MaxSuiteFileBytes = 512 << 10

// MaxTasks is the maximum number of tasks in one suite.
const MaxTasks = 100

// MaxIDLength is the maximum length of suite, task and tag identifiers.
const MaxIDLength = 64

// MaxNameLength is the maximum length of a suite or task name.
const MaxNameLength = 120

// MaxDescriptionLength is the maximum length of a suite or task description.
const MaxDescriptionLength = 2000

// MaxInstructionBytes is the maximum size of a task's instructions.
const MaxInstructionBytes = 32 << 10

// MaxAgentPromptBytes is the maximum size of a task's reproducible agent prompt.
const MaxAgentPromptBytes = 16 << 10

// MaxOutcomes is the maximum number of expected outcomes per task.
const MaxOutcomes = 20

// MaxOutcomeBytes is the maximum size of one expected outcome.
const MaxOutcomeBytes = 512

// MaxChecks is the maximum number of evaluation checks per task.
const MaxChecks = 30

// MaxCheckWeight is the maximum configured integer weight for one check.
const MaxCheckWeight = 1_000_000

// MaxArgv is the maximum number of arguments in a command check.
const MaxArgv = 64

// MaxArgBytes is the maximum size of one command argument.
const MaxArgBytes = 1024

// MaxTextBytes is the maximum size of text in a check.
const MaxTextBytes = 1024

// MaxTags is the maximum number of tags per task.
const MaxTags = 16

// MaxMetadataEntries is the maximum number of metadata entries per suite or task.
const MaxMetadataEntries = 32

// MaxMetadataKeyBytes is the maximum size of a metadata key.
const MaxMetadataKeyBytes = 64

// MaxMetadataValueBytes is the maximum size of a metadata value.
const MaxMetadataValueBytes = 1024

// MaxTimeoutSeconds is the maximum task timeout.
const MaxTimeoutSeconds = 3600

// MaxExitCode is the largest exit status a command check may expect.
const MaxExitCode = 255

// MaxFixtureFiles is the maximum number of files in one fixture directory.
const MaxFixtureFiles = 200

// MaxFixtureFileBytes is the maximum size of one file in a fixture directory.
const MaxFixtureFileBytes = 1 << 20
