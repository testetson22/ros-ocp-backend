package utils

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redhatinsights/ros-ocp-backend/internal/config"
	"github.com/redhatinsights/ros-ocp-backend/internal/logging"
	"github.com/sirupsen/logrus"
)

var log *logrus.Entry = logging.GetLogger()
var cfg *config.Config = config.GetConfig()

func Setup_kruize_performance_profile() {
	// This func needs to be revisited once kruize implements this API
	// Refer - https://github.com/kruize/autotune/blob/mvp_demo/src/main/java/com/autotune/analyzer/Analyzer.java#L50
	list_performance_profile_url := cfg.KruizeUrl + "/listPerformanceProfiles"
	for i := 0; i < 5; i++ {
		log.Infof("Fetching performance profile list")
		response, err := http.Get(list_performance_profile_url)
		if err != nil {
			log.Errorf("An Error Occured %v \n", err)
		} else {
			defer response.Body.Close()
			create_performance_profile_url := cfg.KruizeUrl + "/createPerformanceProfile"
			postBody, err := os.ReadFile("./resource_optimization_openshift.json")
			if err != nil {
				log.Errorf("File reading error: %v \n", err)
				os.Exit(1)
			}
			res, e := http.Post(create_performance_profile_url, "application/json", bytes.NewBuffer(postBody))
			if e != nil {
				log.Errorf("unable to create performance profile in kruize: %v \n", e)
			}
			defer res.Body.Close()
			if res.StatusCode == 201 {
				log.Infof("Performance profile created successfully")
				return
			}
			if res.StatusCode == 409 {
				log.Infof("Performance Profile already exist")
				return
			}
			bodyBytes, _ := io.ReadAll(res.Body)
			data := map[string]interface{}{}
			if err := json.Unmarshal(bodyBytes, &data); err != nil {
				log.Errorf("can not unmarshal response data: %v", err)
				os.Exit(1)
			}
		}
		log.Infof("sleeping for 10 Seconds")
		time.Sleep(10 * time.Second)
	}

}

// ReadCSVFromUrl fetches a CSV file from a URL and returns its contents.
// This function preserves the original URL encoding to avoid invalidating
// S3 presigned URL signatures.
func ReadCSVFromUrl(url string) ([][]string, error) {
	// Parse URL components manually to preserve encoding
	scheme, host, rawPath, rawQuery, err := parseURLComponents(url)
	if err != nil {
		return nil, fmt.Errorf("failed to parse URL: %w", err)
	}

	// Extract hostname without port for the Host header
	// S3 presigned URLs are signed with just the hostname (no port)
	hostname := stripPort(host)

	// Construct URL with RawPath to preserve encoding
	// Path is set to the decoded version (for routing)
	// RawPath is set to the original encoded version (for the actual request)
	decodedPath, _ := neturl.PathUnescape(rawPath)

	reqURL := &neturl.URL{
		Scheme:   scheme,
		Host:     host,
		Path:     decodedPath, // Decoded path for internal routing
		RawPath:  rawPath,     // Original encoded path for the wire
		RawQuery: rawQuery,    // Query string as-is
	}

	req, err := http.NewRequest("GET", reqURL.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	// Override the URL to ensure RawPath is preserved
	req.URL = reqURL
	// Host header must be just the hostname without port
	// S3 signatures are calculated without the port
	req.Host = hostname

	// Create HTTP client with proper TLS configuration
	client := createHTTPClient()

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("HTTP request failed: %w", err)
	}
	defer resp.Body.Close()

	// Check for non-200 responses (S3 errors return XML)
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	// Parse CSV
	reader := csv.NewReader(resp.Body)
	data, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("failed to parse CSV: %w", err)
	}

	return data, nil
}

type uniqueTypes interface {
	int | float64 | string
}

func unique[T uniqueTypes](x []T) []T {
	keys := make(map[T]bool)
	list := []T{}
	for _, entry := range x {
		if _, value := keys[entry]; !value {
			keys[entry] = true
			list = append(list, entry)
		}
	}
	return list
}

func Convert2DarrayToMap(arr [][]string) []map[string]interface{} {
	data := []map[string]interface{}{}
	for i := 1; i < len(arr); i++ {
		m := make(map[string]interface{})
		for j := 0; j < len(arr[0]); j++ {
			if metric, err := strconv.ParseFloat(arr[i][j], 64); err == nil {
				m[arr[0][j]] = metric
			} else {
				m[arr[0][j]] = arr[i][j]
			}
		}
		data = append(data, m)
	}
	return data
}

func ConvertDateToISO8601(date string) string {
	const date_format = "2006-01-02 15:04:05 -0700 MST"
	t, _ := time.Parse(date_format, date)
	return t.Format("2006-01-02T15:04:05.000Z")
}

func ConvertStringToTime(data string) (time.Time, error) {
	dateTime, err := time.Parse("2006-01-02 15:04:05 -0700 MST", data)
	if err != nil {
		return time.Time{}, fmt.Errorf("unable to convert string to time: %s", err)
	}
	return dateTime, nil

}

func ConvertISO8601StringToTime(data string) (time.Time, error) {
	dateTime, err := time.Parse("2006-01-02T15:04:05.000Z", data)
	if err != nil {
		return time.Time{}, fmt.Errorf("unable to convert string to time: %s", err)
	}
	return dateTime, nil
}

func MaxIntervalEndTime(slice []string) (time.Time, error) {
	var converted_date_slice []time.Time
	for _, v := range slice {
		formated_date, err := ConvertStringToTime(v)
		if err != nil {
			return time.Time{}, fmt.Errorf("unable to convert string to time in a slice: %s", err)
		}
		converted_date_slice = append(converted_date_slice, formated_date)

	}
	var max time.Time
	max = converted_date_slice[0]
	for _, ele := range converted_date_slice {
		if max.Before(ele) {
			max = ele
		}
	}
	return max, nil
}

func findInStringSlice(str string, s []string) int {
	for i, e := range s {
		if e == str {
			return i
		}
	}
	return -1
}

func GenerateExperimentName(org_id, source_id, cluster_id, namespace, k8s_object_type, k8s_object_name string) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s|%s", org_id, source_id, cluster_id, namespace, k8s_object_type, k8s_object_name)

}

func StringInSlice(a string, list []string) bool {
	for _, b := range list {
		if b == a {
			return true
		}
	}
	return false
}

func Start_prometheus_server() {
	if cfg.PrometheusPort != "" {
		log.Info("Starting prometheus http server")
		http.Handle("/metrics", promhttp.Handler())
		_ = http.ListenAndServe(fmt.Sprintf(":%s", cfg.PrometheusPort), nil)
	}
}

func NeedRecommOnFirstOfMonth(dbDate time.Time, maxEndTime time.Time) bool {
	if isItFirstOfMonth(maxEndTime) && getDate(maxEndTime).After(getDate(dbDate)) {
		return true
	}
	return false
}

func getDate(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, d.Location())
}

func isItFirstOfMonth(d time.Time) bool {
	_, _, day := d.Date()
	return day == 1
}

// parseURLComponents extracts scheme, host, raw path, and raw query from a URL string
// without decoding any percent-encoded characters
func parseURLComponents(rawURL string) (scheme, host, rawPath, rawQuery string, err error) {
	// Find scheme
	schemeEnd := strings.Index(rawURL, "://")
	if schemeEnd == -1 {
		return "", "", "", "", fmt.Errorf("invalid URL: missing scheme")
	}
	scheme = rawURL[:schemeEnd]
	rest := rawURL[schemeEnd+3:]

	// Find host (ends at first / or ? or end of string)
	pathStart := strings.Index(rest, "/")
	if pathStart == -1 {
		host = rest
		rawPath = "/"
		rawQuery = ""
		return scheme, host, rawPath, rawQuery, nil
	}

	host = rest[:pathStart]
	pathAndQuery := rest[pathStart:]

	// Split path and query
	if qIdx := strings.Index(pathAndQuery, "?"); qIdx != -1 {
		rawPath = pathAndQuery[:qIdx]
		rawQuery = pathAndQuery[qIdx+1:]
	} else {
		rawPath = pathAndQuery
		rawQuery = ""
	}

	return scheme, host, rawPath, rawQuery, nil
}

// stripPort removes the port from a host:port string
func stripPort(hostport string) string {
	// Handle IPv6 addresses like [::1]:8080
	if strings.HasPrefix(hostport, "[") {
		if idx := strings.LastIndex(hostport, "]:"); idx != -1 {
			return hostport[:idx+1]
		}
		return hostport
	}
	// Handle regular host:port
	if idx := strings.LastIndex(hostport, ":"); idx != -1 {
		return hostport[:idx]
	}
	return hostport
}

// createHTTPClient creates an HTTP client with proper TLS configuration
func createHTTPClient() *http.Client {
	tlsConfig := &tls.Config{}

	if certFile := os.Getenv("SSL_CERT_FILE"); certFile != "" {
		caCert, err := os.ReadFile(certFile)
		if err == nil {
			caCertPool := x509.NewCertPool()
			caCertPool.AppendCertsFromPEM(caCert)
			tlsConfig.RootCAs = caCertPool
		}
	}

	return &http.Client{
		Transport: &http.Transport{TLSClientConfig: tlsConfig},
	}
}
