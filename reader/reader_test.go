package reader

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNewReader_File_Success(t *testing.T) {
	f, err := os.CreateTemp("", "testfile")
	require.NoError(t, err)
	defer os.Remove(f.Name())
	_, err = f.WriteString("hello world")
	require.NoError(t, err)
	f.Close()

	r := NewReader(f.Name())
	require.NotNil(t, r)
	defer r.Close()

	buf := make([]byte, 20)
	n, err := r.Read(buf)
	require.NoError(t, err)
	require.Equal(t, 11, n)
	require.Equal(t, "hello world", string(buf[:n]))
}

func TestNewReader_File_NotExist(t *testing.T) {
	r := NewReader("/nonexistent/file.txt")
	require.Nil(t, r, "Should return nil for non-existent file")
}

func TestNewReader_HTTP_Success(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := w.Write([]byte("from http"))
		require.NoError(t, err)
	}))
	defer ts.Close()

	r := NewReader(ts.URL)
	require.NotNil(t, r)
	defer r.Close()

	var out []byte
	buf := make([]byte, 4)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
		}
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
	}
	require.Equal(t, "from http", string(out))
}

func TestNewReader_HTTP_404(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	defer ts.Close()

	r := NewReader(ts.URL)
	require.Nil(t, r, "Should return nil for 404 error")
}

func TestNewReader_UnsupportedScheme(t *testing.T) {
	r := NewReader("ftp://example.com/file.txt")
	require.Nil(t, r, "Should return nil for unsupported scheme")
}

func TestNewReader_Gzip(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		gz := NewRealGzipWriter(w)
		_, err := gz.Write([]byte("gzipped data"))
		require.NoError(t, err)
		gz.Close()
	}))
	defer ts.Close()

	r := NewReader(ts.URL)
	require.NotNil(t, r)
	defer r.Close()

	var out []byte
	buf := make([]byte, 4)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
		}
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
	}
	require.Equal(t, "gzipped data", string(out))
}

func NewRealGzipWriter(w io.Writer) *gzip.Writer {
	return gzip.NewWriter(w)
}

func TestNewReader_EmptySource(t *testing.T) {
	r := NewReader("")
	require.Nil(t, r, "Should return nil for empty source")
}

func TestNewReader_FileScheme(t *testing.T) {
	f, err := os.CreateTemp("", "testfile")
	require.NoError(t, err)
	defer os.Remove(f.Name())
	_, err = f.WriteString("file scheme test")
	require.NoError(t, err)
	f.Close()

	r := NewReader("file://" + f.Name())
	require.NotNil(t, r)
	defer r.Close()

	var out []byte
	buf := make([]byte, 4)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
		}
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
	}
	require.Equal(t, "file scheme test", string(out))
}

func TestNewReader_Caching(t *testing.T) {
	callCount := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.Write([]byte("cached content"))
	}))
	defer ts.Close()

	// First request - should hit the server
	r1 := NewReader(ts.URL)
	require.NotNil(t, r1)
	defer r1.Close()

	var out1 []byte
	buf := make([]byte, 4)
	for {
		n, readErr := r1.Read(buf)
		if n > 0 {
			out1 = append(out1, buf[:n]...)
		}
		if readErr == io.EOF {
			break
		}
		require.NoError(t, readErr)
	}
	require.Equal(t, "cached content", string(out1))
	require.Equal(t, 1, callCount)

	// Second request - should use cache
	r2 := NewReader(ts.URL)
	require.NotNil(t, r2)
	defer r2.Close()

	var out2 []byte
	buf = make([]byte, 4)
	for {
		n, readErr := r2.Read(buf)
		if n > 0 {
			out2 = append(out2, buf[:n]...)
		}
		if readErr == io.EOF {
			break
		}
		require.NoError(t, readErr)
	}
	require.Equal(t, "cached content", string(out2))
	require.Equal(t, 1, callCount, "Should not hit server again")

	// Check cache stats
	hits, cached := r2.GetCacheStats()
	require.True(t, cached)
	require.Greater(t, hits, 0)
}

func TestNewReader_NetworkError(t *testing.T) {
	r := NewReader("http://localhost:99999/nonexistent")
	require.Nil(t, r, "Should return nil for network error")
}

func TestNewReader_LargeFile_Streaming(t *testing.T) {
	f, err := os.CreateTemp("", "largefile")
	require.NoError(t, err)
	defer os.Remove(f.Name())

	largeData := make([]byte, 1024*1024)
	for i := range largeData {
		largeData[i] = byte(i % 256)
	}
	_, err = f.Write(largeData)
	require.NoError(t, err)
	f.Close()

	r := NewReader(f.Name())
	require.NotNil(t, r)
	defer r.Close()

	totalRead := 0
	buf := make([]byte, 8192)
	for {
		n, err := r.Read(buf)
		totalRead += n
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
	}
	require.Equal(t, len(largeData), totalRead)
}

func TestNewReader_LargeURL_NoCache(t *testing.T) {
	largeData := make([]byte, 15*1024*1024) // 15MB > 10MB limit
	for i := range largeData {
		largeData[i] = byte(i % 256)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(largeData)))
		w.Write(largeData)
	}))
	defer ts.Close()

	r := NewReader(ts.URL)
	require.NotNil(t, r)
	defer r.Close()

	totalRead := 0
	buf := make([]byte, 8192)
	for {
		n, err := r.Read(buf)
		totalRead += n
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
	}
	require.Equal(t, len(largeData), totalRead)

	hits, cached := r.GetCacheStats()
	require.False(t, cached, "Large file should not be cached")
	require.Equal(t, 0, hits)
}

func TestNewReader_SmallURL_Cached(t *testing.T) {
	smallData := []byte("small content that should be cached")

	callCount := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(smallData)))
		w.Write(smallData)
	}))
	defer ts.Close()

	r1 := NewReader(ts.URL)
	require.NotNil(t, r1)

	data1, err := io.ReadAll(r1)
	require.NoError(t, err)
	r1.Close()
	require.Equal(t, smallData, data1)
	require.Equal(t, 1, callCount)

	r2 := NewReader(ts.URL)
	require.NotNil(t, r2)

	data2, err := io.ReadAll(r2)
	require.NoError(t, err)
	r2.Close()
	require.Equal(t, smallData, data2)
	require.Equal(t, 1, callCount, "Should not hit server again")

	hits, cached := r2.GetCacheStats()
	require.True(t, cached)
	require.Greater(t, hits, 0)
}
