# DogGO

DogGO watches scheduled jobs: each job sends a **Heartbeat** on a schedule, and DogGO alerts when one stops arriving.

## Monitoring

**Monitor**:
One watched job, with an expected interval between **Heartbeats** and a grace period for lateness.
_Avoid_: service, check, server

**Heartbeat**:
A signal from a job saying it ran; resets the **Monitor**'s clock.
_Avoid_: ping (in prose), check-in

## Liveness

**Due**:
The moment the interval has elapsed since the last **Heartbeat** and the next one is expected.
_Avoid_: deadline, expected time

**Late**:
A **Monitor** that is past **Due** but still within its grace period.
_Avoid_: overdue, missed

**Grace end**:
When a **Monitor**'s grace period runs out after **Due**.
_Avoid_: trigger time, timeout

**Deadline**:
The moment a **Monitor** becomes **Down** without a **Heartbeat**: its **Grace end**, or, after a **Monitoring gap**, 24 minutes after the later of its **Grace end** and the gap's end.
_Avoid_: due date, timeout

**Down**:
A **Monitor** whose **Deadline** passed without a **Heartbeat**.
_Avoid_: failed, dead, offline

**Unknown**:
An active **Monitor** whose **Grace end** passed during a **Monitoring gap**, so DogGO can't say whether the job stopped.
_Avoid_: stale, uncertain

**Monitoring gap**:
A period when DogGO itself wasn't watching (an outage or restart), so missing **Heartbeats** can't be held against a **Monitor**.
_Avoid_: coverage gap (in prose), downtime
