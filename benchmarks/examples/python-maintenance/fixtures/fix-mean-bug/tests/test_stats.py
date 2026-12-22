import pytest

from stats import mean


def test_mean_of_positive_numbers():
    assert mean([1, 2, 3]) == 2


def test_mean_handles_negative_numbers():
    assert mean([-1, 1]) == 0


def test_mean_of_empty_list_raises_value_error():
    with pytest.raises(ValueError):
        mean([])
