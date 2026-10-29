// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"fmt"
	"strconv"

	"kive/bucket"
	"kive/store"
)

// PortAssignments maps job name → port key → assigned number.
type PortAssignments map[string]map[string]int

// GetAllPortAssignments loads current job_ports rows keyed by job and port name.
func GetAllPortAssignments(tx store.Tx) (PortAssignments, error) {
	ports, err := tx.ListPorts()
	if err != nil {
		return nil, err
	}
	assignments := make(PortAssignments)
	for _, row := range ports {
		jobName, err := LookupNaturalKey(tx, PublicIDKindJob, row.JobID)
		if err != nil {
			return nil, err
		}
		if jobName == "" {
			continue
		}
		if assignments[jobName] == nil {
			assignments[jobName] = make(map[string]int)
		}
		assignments[jobName][row.Name] = row.Port
	}
	return assignments, nil
}

// GetPortMap returns port name → number for one job.
func GetPortMap(tx store.Tx, jobName string) (map[string]string, error) {
	jobID, err := LookupPublicID(tx, PublicIDKindJob, jobName)
	if err != nil {
		return nil, err
	}
	if jobID == "" {
		return map[string]string{}, nil
	}
	rows, err := tx.ListPortsForJob(jobID)
	if err != nil {
		return nil, err
	}
	ports := make(map[string]string)
	for _, row := range rows {
		ports[row.Name] = strconv.Itoa(row.Port)
	}
	return ports, nil
}

// GetPortMapInt returns port name → number for one job.
func GetPortMapInt(tx store.Tx, jobName string) (map[string]int, error) {
	stringPorts, err := GetPortMap(tx, jobName)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(stringPorts))
	for name, value := range stringPorts {
		port, err := parsePortNumber(value)
		if err != nil {
			return nil, bucket.DatabaseError(err)
		}
		out[name] = port
	}
	return out, nil
}

// GetPortNumber returns the assigned port number for one job port name.
func GetPortNumber(tx store.Tx, jobName, portName string) (int, error) {
	jobID, err := LookupPublicID(tx, PublicIDKindJob, jobName)
	if err != nil {
		return 0, err
	}
	if jobID == "" {
		return 0, fmt.Errorf("%w: job %s port %q", bucket.ErrInvalidManifest, jobName, portName)
	}
	port, ok, err := tx.GetPort(jobID, portName)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("%w: job %s port %q", bucket.ErrInvalidManifest, jobName, portName)
	}
	return port, nil
}
