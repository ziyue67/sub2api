package service

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestUploadEndpointVisibility(t *testing.T) {
	const visible = `[{"name":"A","endpoint":"https://a.example/v1","description":"","upload_probe":true}]`
	require.JSONEq(t, visible, publicCustomEndpoints(`[{"hidden":true,"name":"B","endpoint":"https://b.example","upload_probe":true},`+visible[1:]))
	require.JSONEq(t, "[]", publicCustomEndpoints("bad"))
}
