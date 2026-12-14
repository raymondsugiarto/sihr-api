// Package response writes the standard JSON envelope used by every endpoint.
//
//	{
//	  "code": "SUCCESS",
//	  "message": "success",
//	  "errors": [],
//	  "data": { ... },              // omitted when there is no data
//	  "timestamp": "2026-10-29T05:00:00Z"
//	}
//
// The request ID is returned in the X-Request-ID response header, not in the body.
package response

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/xlsx"
)

// CodeSuccess is the code for every successful response. Error codes come from apperror.
const CodeSuccess = "SUCCESS"

// Response is the single envelope shape for success and error responses.
type Response[T any] struct {
	HTTPCode  int                    `json:"-"`
	Code      string                 `json:"code"`
	Message   string                 `json:"message"`
	Errors    []apperror.ErrorDetail `json:"errors"`
	Data      T                      `json:"data,omitempty"`
	Timestamp time.Time              `json:"timestamp"`
}

// Write sends r with its HTTPCode. Errors is always an array (never null) and Timestamp is set here.
func Write[T any](c fiber.Ctx, r Response[T]) error {
	if r.Errors == nil {
		r.Errors = []apperror.ErrorDetail{}
	}
	r.Timestamp = time.Now().UTC()
	return c.Status(r.HTTPCode).JSON(r)
}

// Success writes a success envelope with a custom status and message.
func Success[T any](c fiber.Ctx, httpCode int, message string, data T) error {
	return Write(c, Response[T]{HTTPCode: httpCode, Code: CodeSuccess, Message: message, Data: data})
}

// OK -> 200 with data.
func OK[T any](c fiber.Ctx, data T) error {
	return Success(c, fiber.StatusOK, "success", data)
}

// Created -> 201 with the created resource.
func Created[T any](c fiber.Ctx, data T) error {
	return Success(c, fiber.StatusCreated, "created", data)
}

// Message -> 200 without data (e.g. after delete). Keeps the envelope, unlike 204 No Content.
func Message(c fiber.Ctx, message string) error {
	return Write(c, Response[any]{HTTPCode: fiber.StatusOK, Code: CodeSuccess, Message: message})
}

// Error writes an error envelope. Only called by the global error handler.
func Error(c fiber.Ctx, e *apperror.Error) error {
	return Write(c, Response[any]{
		HTTPCode: e.Status,
		Code:     string(e.Code),
		Message:  e.Message,
		Errors:   e.Details,
	})
}

// File sends a downloadable file (CSV export). It is the one success response besides 204 that
// does not use the envelope, because the body is the file itself.
func File(c fiber.Ctx, filename, contentType string, body []byte) error {
	c.Attachment(filename)
	c.Set(fiber.HeaderContentType, contentType)
	return c.Status(fiber.StatusOK).Send(body)
}

// Export sends a table export as CSV, or as an Excel workbook with ?format=xlsx. The services
// produce the CSV; the workbook is built from it so both formats always hold the same rows.
// filename is the CSV name; the workbook gets the same name with .xlsx.
func Export(c fiber.Ctx, filename string, csvBody []byte) error {
	switch strings.ToLower(c.Query("format")) {
	case "", "csv":
		return File(c, filename, "text/csv; charset=utf-8", csvBody)
	case "xlsx":
		base := strings.TrimSuffix(filename, ".csv")
		book, err := xlsx.FromCSV(sheetName(base), csvBody)
		if err != nil {
			return err
		}
		return File(c, base+".xlsx", xlsx.ContentType, book)
	default:
		return apperror.Field("format", "must be csv or xlsx")
	}
}

// sheetName is a valid Excel sheet title (at most 31 characters, none of : \ / ? * [ ]).
func sheetName(s string) string {
	s = strings.NewReplacer(":", " ", "\\", " ", "/", " ", "?", " ", "*", " ", "[", " ", "]", " ").Replace(s)
	if r := []rune(s); len(r) > 31 {
		s = string(r[:31])
	}
	if strings.TrimSpace(s) == "" {
		return "Export"
	}
	return s
}

// NoContent -> 204 with an empty body (DELETE).
func NoContent(c fiber.Ctx) error {
	return c.SendStatus(fiber.StatusNoContent)
}
