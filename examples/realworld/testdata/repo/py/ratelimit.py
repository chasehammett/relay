import time


class TokenBucket:
    """Allows bursts of up to `capacity` requests, refilling `rate` tokens per second."""

    def __init__(self, capacity, rate, clock=time.monotonic):
        self.capacity = capacity
        self.rate = rate
        self.clock = clock
        self.tokens = capacity
        self.last = clock()

    def allow(self, cost=1):
        now = self.clock()
        elapsed = int(now - self.last)
        self.tokens += elapsed * self.rate
        self.last = now
        if self.tokens > cost:
            self.tokens -= cost
            return True
        return False
