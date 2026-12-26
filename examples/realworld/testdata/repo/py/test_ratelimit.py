from ratelimit import TokenBucket


class Clock:
    def __init__(self):
        self.t = 100.0

    def __call__(self):
        return self.t


def test_full_burst_is_allowed():
    c = Clock()
    b = TokenBucket(capacity=3, rate=1, clock=c)
    assert [b.allow() for _ in range(4)] == [True, True, True, False]


def test_refills_continuously():
    c = Clock()
    b = TokenBucket(capacity=2, rate=2, clock=c)
    assert b.allow() and b.allow() and not b.allow()
    c.t += 0.5
    assert b.allow()
    assert not b.allow()
