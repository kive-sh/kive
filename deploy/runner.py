# This is free and unencumbered software released into the public domain.
# Anyone is free to copy, modify, publish, use, compile, sell, or distribute
# this software for any purpose. See the LICENSE file (The Unlicense).

import argparse
import json
import os
import subprocess
import sys

WORKER_INSTALL_ROOT = "/opt/kive"


def get_jobs(bucket):
    """Read and return the jobs from the JSON file for the given bucket."""
    path = f"{WORKER_INSTALL_ROOT}/{bucket}/jobs.json"
    with open(path, "r") as file:
        jobs = json.load(file)
    return jobs


def run_job(bucket, job, command):
    """Run the make command for a single job."""
    job_path = f"{WORKER_INSTALL_ROOT}/{bucket}/jobs/{job}"
    if os.path.exists(job_path):
        subprocess.run(["make", "-s", "-C", job_path, command], check=True)
    else:
        print(f"runner: {job_path} missing; skip {command}", file=sys.stderr)


def run_jobs(bucket, command, job_list):
    """Run the given command for each job in the job list."""
    for job in job_list:
        run_job(bucket, job, command)


def parse_args():
    """Parse and return the command-line arguments."""
    parser = argparse.ArgumentParser()
    parser.add_argument("bucket", help="Bucket name")
    parser.add_argument("cmd", help="Command to run (e.g. start, restart, etc.)")
    parser.add_argument(
        "--jobs",
        help="Comma-separated list of jobs to run (if not provided, all available jobs are used)",
        default=None
    )
    return parser.parse_args()


def main():
    args = parse_args()

    # If --jobs is given, split the string into a list
    if args.jobs:
        args.jobs = args.jobs.split(",")

    # Read jobs data from the JSON file
    jobs_data = get_jobs(args.bucket)
    all_jobs = [j.get("job") for j in jobs_data]

    # Decide which jobs to run based on the command and jobs provided
    if args.cmd in ["start", "restart"] and not args.jobs:
        # Run only the jobs that are not disabled
        jobs_to_run = [
            job.get("job") for job in jobs_data if job.get("disabled", 0) == 0
        ]
    else:
        if args.jobs:
            # Not filtered by jobs.json: deploy rewrites it mid-run without removed
            # jobs, and those still need stop while their directory exists.
            jobs_to_run = args.jobs
        else:
            jobs_to_run = all_jobs

    run_jobs(args.bucket, args.cmd, jobs_to_run)


if __name__ == "__main__":
    main()
