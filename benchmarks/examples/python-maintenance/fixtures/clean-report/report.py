import os
import sys


def render_report(a):
    t = 0
    for x in a:
        t = t + x
    return "total=" + str(t)
