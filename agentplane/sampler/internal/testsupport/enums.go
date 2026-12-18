package testsupport

import (
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

// ExecToolEncoding is the settings value of a model route's exec tool encoding.
func ExecToolEncoding(encoding protocol.ExecEncoding) *samplerconfig.ExecEncoding {
	switch encoding {
	case protocol.ExecEncodingFreeform:
		return samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum()
	case protocol.ExecEncodingJSON:
		return samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()
	}
	panic(fmt.Sprintf("unknown exec encoding %q", encoding))
}

// APIDialect is the settings value of a Responses route's dialect.
func APIDialect(dialect responses.Dialect) *samplerconfig.ResponsesDialect {
	switch dialect {
	case responses.DialectLite:
		return samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()
	case responses.DialectStandard:
		return samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum()
	}
	panic(fmt.Sprintf("unknown Responses dialect %q", dialect))
}
