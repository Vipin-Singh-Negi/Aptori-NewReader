package reader

/*
Objective
Implement a Reader type that can read bytes from a file or a URL. The type must satisfy the io.Reader interface.

Requirements
Implement NewReader(source string) *Reader
Determines if source is a file path or a URL and initializes Reader.
Supports "file", "http", and "https" schemes.
Implement the Reader type
Must satisfy the io.Reader interface.
Reads data from a local file or an HTTP(S) resource.
Handle errors properly
Handle invalid URLs, non-existent files, and network errors.
Write unit tests
Use Testify to verify behavior.
Cover success cases and error cases.

Bonus (Optional but Encouraged)
Implement caching for repeated URL requests.
Support gzip-compressed responses for HTTP sources.

Support streaming large files efficiently.
*/
import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	HTTP         = "http"
	HTTPS        = "https"
	FILE         = "file"
	HTTP_TIMEOUT = 30 * time.Second
)

// Reader implements io.Reader for both file and URL sources
type Reader struct {
	source     string
	reader     io.ReadCloser
	isURL      bool
	underlying io.Reader
	cache      *Cache
}

// LRU Cache stores downloaded URL content
type Cache struct {
	mu        sync.RWMutex
	data      map[string]*cacheEntry
	limit     int // Total cache size limit
	maxSize   int // Maximum size for a single cached item
	totalSize int
}

type cacheEntry struct {
	data      []byte
	hits      int
	timestamp time.Time
}

var globalCache = &Cache{
	data:      make(map[string]*cacheEntry),
	limit:     100 * 1024 * 1024, // 100MB
	maxSize:   10 * 1024 * 1024,  // 10MB
	totalSize: 0,
}

func NewReader(source string) *Reader {
	if source == "" {
		fmt.Println("source cannot be empty")
		return nil
	}

	r := &Reader{
		source: source,
		cache:  globalCache,
	}

	parsed, err := url.Parse(source)
	if err != nil {
		fmt.Printf("unable to parse the source: %v\n", err)
		return nil
	}

	// Handle plain file paths (no scheme or file:// scheme)
	if parsed.Scheme == "" || parsed.Scheme == FILE {
		if err := r.initFile(parsed); err != nil {
			return nil
		}
	} else if parsed.Scheme == HTTP || parsed.Scheme == HTTPS {
		r.isURL = true
		if err := r.initURL(parsed); err != nil {
			return nil
		}
	} else {
		fmt.Printf("unsupported scheme: %s (only file, http, and https are supported)\n", parsed.Scheme)
		return nil
	}

	return r
}

// initFile initializes the reader for a file source
func (r *Reader) initFile(parsed *url.URL) error {
	source := r.source
	if parsed.Scheme == FILE {
		source = parsed.Path
	}

	f, err := os.Open(source)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("file not found: %s", source)
		}
		return fmt.Errorf("failed to open file: %w", err)
	}

	r.reader = f
	r.underlying = f
	return nil
}

// initURL initializes the reader for a URL source
func (r *Reader) initURL(parsed *url.URL) error {
	// Check cache first
	if cached := r.cache.get(r.source); cached != nil {
		r.underlying = &cachedReader{data: cached}
		return nil
	}

	if parsed.Scheme != HTTP && parsed.Scheme != HTTPS {
		return fmt.Errorf("unsupported URL scheme: %s", parsed.Scheme)
	}

	client := &http.Client{
		Timeout: HTTP_TIMEOUT,
	}

	// Make request
	req, err := http.NewRequest("GET", r.source, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	// Accept gzip encoding
	req.Header.Set("Accept-Encoding", "gzip")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to fetch URL: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return fmt.Errorf("HTTP error: %d %s", resp.StatusCode, resp.Status)
	}

	// Handle gzip compression
	var bodyReader io.ReadCloser = resp.Body
	if strings.Contains(resp.Header.Get("Content-Encoding"), "gzip") {
		gzReader, err := gzip.NewReader(resp.Body)
		if err != nil {
			resp.Body.Close()
			return fmt.Errorf("failed to create gzip reader: %w", err)
		}
		bodyReader = &gzipReadCloser{
			gzReader: gzReader,
			body:     resp.Body,
		}
	}

	r.reader = bodyReader

	// Determine if we should cache based on Content-Length
	shouldCache := true
	if contentLength := resp.ContentLength; contentLength > 0 {
		if contentLength > int64(r.cache.maxSize) {
			shouldCache = false
		}
	}

	if shouldCache {
		r.underlying = &cachingReader{
			source:  r.source,
			reader:  bodyReader,
			cache:   r.cache,
			maxSize: r.cache.maxSize,
			buffer:  make([]byte, 0, 32*1024), // 32KB
		}
	} else {
		// no caching for large files, stream directly
		r.underlying = bodyReader
	}

	return nil
}

// Read implements io.Reader interface
func (r *Reader) Read(p []byte) (n int, err error) {
	if r.underlying == nil {
		return 0, fmt.Errorf("reader not initialized")
	}
	return r.underlying.Read(p)
}

// Close closes the underlying reader if it implements io.Closer
func (r *Reader) Close() error {
	if r.reader != nil {
		return r.reader.Close()
	}
	return nil
}

type gzipReadCloser struct {
	gzReader *gzip.Reader
	body     io.ReadCloser
}

func (g *gzipReadCloser) Read(p []byte) (n int, err error) {
	return g.gzReader.Read(p)
}

func (g *gzipReadCloser) Close() error {
	g.gzReader.Close()
	return g.body.Close()
}

// cachingReader wraps an io.Reader and caches the data
type cachingReader struct {
	source  string
	reader  io.Reader
	cache   *Cache
	buffer  []byte
	maxSize int  // Maximum size to cache
	stopped bool // Stop caching if size exceeded
}

func (c *cachingReader) Read(p []byte) (n int, err error) {
	n, err = c.reader.Read(p)

	// Only cache if we haven't stopped and haven't exceeded max size
	if !c.stopped && n > 0 {
		// Check if adding this chunk would exceed max size
		if len(c.buffer)+n > c.maxSize {
			c.stopped = true
			c.buffer = nil // Free memory
		} else {
			c.buffer = append(c.buffer, p[:n]...)
		}
	}

	// If reached EOF and haven't exceeded size limit, cache the data
	if err == io.EOF && !c.stopped && len(c.buffer) > 0 {
		c.cache.set(c.source, c.buffer)
	}

	return n, err
}

// cachedReader reads from cached data
type cachedReader struct {
	data   []byte
	offset int
}

func (c *cachedReader) Read(p []byte) (n int, err error) {
	if c.offset >= len(c.data) {
		return 0, io.EOF
	}

	n = copy(p, c.data[c.offset:])
	c.offset += n

	if c.offset >= len(c.data) {
		return n, io.EOF
	}

	return n, nil
}

func (c *Cache) get(key string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()

	if entry, exists := c.data[key]; exists {
		entry.hits++
		entry.timestamp = time.Now()
		return entry.data
	}
	return nil
}

func (c *Cache) set(key string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	dataSize := len(data)

	// Don't cache if item exceeds individual item size limit
	if dataSize > c.maxSize {
		return
	}

	// Evict entries using LRU
	for c.totalSize+dataSize > c.limit && len(c.data) > 0 {
		c.evictOldest()
	}

	// NO Caching
	if c.totalSize+dataSize > c.limit {
		return
	}

	c.data[key] = &cacheEntry{
		data:      data,
		hits:      0,
		timestamp: time.Now(),
	}
	c.totalSize += dataSize
}

func (c *Cache) evictOldest() {
	var oldestKey string
	var oldestTime time.Time
	first := true

	for key, entry := range c.data {
		if first || entry.timestamp.Before(oldestTime) {
			oldestKey = key
			oldestTime = entry.timestamp
			first = false
		}
	}

	if oldestKey != "" {
		c.totalSize -= len(c.data[oldestKey].data)
		delete(c.data, oldestKey)
	}
}

// GetCacheStats returns cache statistics
func (r *Reader) GetCacheStats() (hits int, cached bool) {
	if !r.isURL {
		return 0, false
	}

	r.cache.mu.RLock()
	defer r.cache.mu.RUnlock()

	if entry, exists := r.cache.data[r.source]; exists {
		return entry.hits, true
	}
	return 0, false
}
