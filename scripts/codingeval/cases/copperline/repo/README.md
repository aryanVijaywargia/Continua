# copperline

The job queue of a print shop. A job is a file, a paper and a number of copies.

- `app/queue.py` takes the jobs, `app/spool.py` sends them to the presses.
- `make plates` makes the plates for the next day.
- `tools/seed.py` fills an empty shop with sample jobs.
