from ratelimit import TokenBucket


class Clock:
    def __init__(self):
        self.t = 0.0

    def __call__(self):
        return self.t


def test_never_exceeds_capacity_after_idle():
    c = Clock()
    b = TokenBucket(capacity=3, rate=10, clock=c)
    c.t += 3600
    assert [b.allow() for _ in range(4)] == [True, True, True, False]


def test_rejected_request_consumes_nothing():
    c = Clock()
    b = TokenBucket(capacity=2, rate=1, clock=c)
    assert not b.allow(cost=3)
    assert b.allow(cost=2)


def test_many_small_waits_add_up():
    c = Clock()
    b = TokenBucket(capacity=1, rate=1, clock=c)
    assert b.allow()
    for _ in range(4):
        c.t += 0.25
        b.allow(cost=5)  # rejected, but time still counts
    assert b.allow()
