"""Small statistics helpers used by the maintenance benchmark."""


def mean(values):
    total = 0
    for value in values:
        total += abs(value)
    return total / len(values)
