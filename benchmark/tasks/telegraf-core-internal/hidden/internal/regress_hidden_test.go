package internal

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func hiddenGzipPayload(t *testing.T, size int) ([]byte, []byte) {
	t.Helper()
	data := bytes.Repeat([]byte("cpu,host=a value=1i\n"), size/20+1)[:size]
	enc, err := NewGzipEncoder()
	require.NoError(t, err)
	payload, err := enc.Encode(data)
	require.NoError(t, err)
	return data, append([]byte(nil), payload...)
}

func TestHiddenGzipDecodeUnderLimit(t *testing.T) {
	data, payload := hiddenGzipPayload(t, 1000)
	dec := NewGzipDecoder(WithMaxDecompressionSize(1024))
	actual, err := dec.Decode(payload)
	require.NoError(t, err)
	require.Equal(t, data, actual)
}

func TestHiddenGzipDecodeOneByteOverLimit(t *testing.T) {
	_, payload := hiddenGzipPayload(t, 1025)
	dec := NewGzipDecoder(WithMaxDecompressionSize(1024))
	actual, err := dec.Decode(payload)
	require.Error(t, err)
	require.Empty(t, actual)
}

func TestHiddenGzipDecodeFarOverLimit(t *testing.T) {
	_, payload := hiddenGzipPayload(t, 64*1024)
	dec := NewGzipDecoder(WithMaxDecompressionSize(1024))
	actual, err := dec.Decode(payload)
	require.Error(t, err)
	require.Empty(t, actual)
}

func TestHiddenContentDecoderGzipOverLimit(t *testing.T) {
	_, payload := hiddenGzipPayload(t, 4096)
	dec, err := NewContentDecoder("gzip", WithMaxDecompressionSize(2048))
	require.NoError(t, err)
	_, err = dec.Decode(payload)
	require.Error(t, err)
}

func TestHiddenAutoDecoderGzipOverLimit(t *testing.T) {
	_, payload := hiddenGzipPayload(t, 4096)
	dec, err := NewContentDecoder("auto", WithMaxDecompressionSize(2048))
	require.NoError(t, err)
	dec.SetEncoding("gzip")
	_, err = dec.Decode(payload)
	require.Error(t, err)
}

func TestHiddenGzipDecodeRecoversAfterOversize(t *testing.T) {
	_, big := hiddenGzipPayload(t, 8192)
	data, small := hiddenGzipPayload(t, 500)
	dec := NewGzipDecoder(WithMaxDecompressionSize(1024))
	_, err := dec.Decode(big)
	require.Error(t, err)
	actual, err := dec.Decode(small)
	require.NoError(t, err)
	require.Equal(t, data, actual)
}
