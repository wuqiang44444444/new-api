package common

import (
	"bytes"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
)

// ProjectClientResponseModel replaces protocol model identifiers at delivery.
// The provider payload remains available to billing and diagnostics.
func ProjectClientResponseModel(c *gin.Context, data []byte, paths ...string) []byte {
	if c == nil {
		return data
	}
	model := GetContextKeyString(c, constant.ContextKeyOriginalModel)
	if model == "" || !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return data
	}
	for _, path := range paths {
		field := ojson.GetBytesNoCopy(data, path)
		if field.Type != ojson.String || field.Str == "" || field.Str == model {
			continue
		}
		if projected, err := ojson.SetBytes(data, path, model); err == nil {
			data = projected
		}
	}
	return data
}

func ProjectClientEventModel(c *gin.Context, data string, paths ...string) string {
	original := StringToByteSlice(data)
	projected := ProjectClientResponseModel(c, original, paths...)
	if bytes.Equal(projected, original) {
		return data
	}
	return string(projected)
}
