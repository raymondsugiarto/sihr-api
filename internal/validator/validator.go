// Package validator plugs go-playground/validator into Fiber's binder.
// Once registered as fiber.Config.StructValidator, every c.Bind().Body/Query call validates
// the target struct and returns *apperror.Error on failure.
//
// Custom tags (shape-only rules shared by several modules):
//
//	date      "YYYY-MM-DD"
//	month     "YYYY-MM"
//	hhmm      "HH:MM" 24h clock time
//	timezone  IANA zone name loadable by time.LoadLocation
//	hexcolor6 "#RRGGBB"
package validator

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/go-playground/validator/v10"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
)

var (
	hhmmRe  = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
	colorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
)

// Validator implements fiber.StructValidator.
type Validator struct {
	v *validator.Validate
}

// New builds a validator that reports fields by their json/query name.
func New() *Validator {
	v := validator.New(validator.WithRequiredStructEnabled())
	// Report field names as the client sees them (json/query tag), not Go field names.
	v.RegisterTagNameFunc(func(f reflect.StructField) string {
		for _, tag := range []string{"json", "query", "params", "form"} {
			name := strings.SplitN(f.Tag.Get(tag), ",", 2)[0]
			if name == "-" {
				return ""
			}
			if name != "" {
				return name
			}
		}
		return f.Name
	})
	mustRegister(v, "date", func(fl validator.FieldLevel) bool {
		_, err := time.Parse(time.DateOnly, fl.Field().String())
		return err == nil
	})
	mustRegister(v, "month", func(fl validator.FieldLevel) bool {
		_, err := time.Parse("2006-01", fl.Field().String())
		return err == nil
	})
	mustRegister(v, "hhmm", func(fl validator.FieldLevel) bool { return hhmmRe.MatchString(fl.Field().String()) })
	mustRegister(v, "hexcolor6", func(fl validator.FieldLevel) bool { return colorRe.MatchString(fl.Field().String()) })
	mustRegister(v, "timezone", func(fl validator.FieldLevel) bool {
		s := fl.Field().String()
		if s == "" || strings.EqualFold(s, "local") {
			return false
		}
		_, err := time.LoadLocation(s)
		return err == nil
	})
	return &Validator{v: v}
}

func mustRegister(v *validator.Validate, tag string, fn validator.Func) {
	if err := v.RegisterValidation(tag, fn); err != nil {
		panic(fmt.Sprintf("register validation %s: %v", tag, err))
	}
}

// Validate implements fiber.StructValidator.
func (val *Validator) Validate(out any) error {
	err := val.v.Struct(out)
	if err == nil {
		return nil
	}

	var verrs validator.ValidationErrors
	if !errors.As(err, &verrs) {
		return apperror.Internal(err)
	}

	details := make([]apperror.ErrorDetail, 0, len(verrs))
	for _, fe := range verrs {
		details = append(details, apperror.ErrorDetail{Field: fieldPath(fe), Message: message(fe)})
	}
	return apperror.Validation(details)
}

// fieldPath drops the top-level struct name and embedded struct names (Go identifiers), keeping
// the client-facing path: "CreateTenantInput.SignupInput.companyCode" -> "companyCode",
// "CreateTemplateInput.days[0].shiftId" -> "days[0].shiftId".
func fieldPath(fe validator.FieldError) string {
	parts := strings.Split(fe.Namespace(), ".")
	if len(parts) <= 1 {
		return fe.Field()
	}
	kept := make([]string, 0, len(parts)-1)
	for i, p := range parts[1:] {
		last := i == len(parts)-2
		if !last && p != "" && unicode.IsUpper(rune(p[0])) {
			continue
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, ".")
}

func message(fe validator.FieldError) string {
	switch fe.Tag() {
	case "required":
		return "is required"
	case "email":
		return "must be a valid email address"
	case "min":
		return fmt.Sprintf("must be at least %s", fe.Param())
	case "max":
		return fmt.Sprintf("must be at most %s", fe.Param())
	case "len":
		return fmt.Sprintf("must have length %s", fe.Param())
	case "gte":
		return fmt.Sprintf("must be greater than or equal to %s", fe.Param())
	case "lte":
		return fmt.Sprintf("must be less than or equal to %s", fe.Param())
	case "oneof":
		return fmt.Sprintf("must be one of: %s", fe.Param())
	case "uuid", "uuid4":
		return "must be a valid UUID"
	case "alphanum":
		return "must contain only letters and digits"
	case "date":
		return "must be a date in YYYY-MM-DD format"
	case "month":
		return "must be a month in YYYY-MM format"
	case "hhmm":
		return "must be a time in HH:MM (24h) format"
	case "hexcolor6":
		return "must be a colour in #RRGGBB format"
	case "timezone":
		return "must be a valid IANA timezone, e.g. Asia/Jakarta"
	case "latitude":
		return "must be a valid latitude"
	case "longitude":
		return "must be a valid longitude"
	case "dive", "unique":
		return "contains invalid or duplicate values"
	default:
		return fmt.Sprintf("failed rule %q", fe.Tag())
	}
}

// PathUUID returns the path parameter name, or a 400 error when it is not a UUID.
func PathUUID(c fiber.Ctx, name string) (string, error) {
	id := c.Params(name)
	if _, err := uuid.Parse(id); err != nil {
		return "", apperror.BadRequest(name + " must be a valid UUID")
	}
	return id, nil
}
