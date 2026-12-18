package methodology

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestEngineValidateValid — валидный снимок: версия резолвится, warnings
// совпадают с Compute, ошибки нет.
func TestEngineValidateValid(t *testing.T) {
	e := newEngine(t)
	in := seedInput(t)

	def, warnings, err := e.Validate(MethodCombined, 0, in)
	require.NoError(t, err)
	require.Equal(t, MethodCombined, def.Code)
	require.Equal(t, 1, def.Version)
	require.NotNil(t, warnings)

	out, cerr := e.Compute(MethodCombined, 0, in)
	require.NoError(t, cerr)
	require.Equal(t, out.Result.Warnings, warnings)
}

// TestEngineValidateExplicitVersion — явная активная версия резолвится так же,
// как version=0.
func TestEngineValidateExplicitVersion(t *testing.T) {
	e := newEngine(t)

	def, _, err := e.Validate(MethodComparative, 1, seedInput(t))
	require.NoError(t, err)
	require.Equal(t, MethodComparative, def.Code)
	require.Equal(t, 1, def.Version)
}

// TestEngineValidateFaults — ошибки входа и неизвестные методика/версия
// возвращаются как *Fault (а не как «молчаливый ноль»).
func TestEngineValidateFaults(t *testing.T) {
	e := newEngine(t)

	t.Run("invalid input", func(t *testing.T) {
		in := seedInput(t)
		in.SubjectAreaM2 = nil
		_, warnings, err := e.Validate(MethodComparative, 0, in)
		require.Error(t, err)
		require.Nil(t, warnings)
		var fault *Fault
		require.True(t, errors.As(err, &fault))
		require.Equal(t, KindValidation, fault.Kind)
		require.Equal(t, "invalid_comparative_input", fault.Code)
		require.NotEmpty(t, fault.Fields)
	})

	t.Run("unknown method", func(t *testing.T) {
		_, _, err := e.Validate("no.such.v1", 0, seedInput(t))
		require.Error(t, err)
		var fault *Fault
		require.True(t, errors.As(err, &fault))
		require.Equal(t, KindNotFound, fault.Kind)
		require.Equal(t, "method_not_found", fault.Code)
	})

	t.Run("unknown version", func(t *testing.T) {
		_, _, err := e.Validate(MethodComparative, 2, seedInput(t))
		require.Error(t, err)
		var fault *Fault
		require.True(t, errors.As(err, &fault))
		require.Equal(t, KindUnsupported, fault.Kind)
		require.Equal(t, "unsupported_method_version", fault.Code)
	})
}
