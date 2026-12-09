package inference

import (
	"github.com/stretchr/testify/require"
	"math"
	"testing"
)

func TestChargeUsesExactMicrodollarsAndRoundsOnce(t *testing.T) {
	p := Price{InputMicroUSDPerMillion: 2_000_000, OutputMicroUSDPerMillion: 10_000_000}
	amount, err := charge(100_000, 5_000, p)
	require.NoError(t, err)
	require.EqualValues(t, 250_000, amount)
	amount, err = charge(1, 1, Price{InputMicroUSDPerMillion: 1, OutputMicroUSDPerMillion: 1})
	require.NoError(t, err)
	require.EqualValues(t, 1, amount)
	_, err = charge(math.MaxInt64, math.MaxInt64, p)
	require.Error(t, err)
	_, err = charge(-1, 0, p)
	require.Error(t, err)
}
