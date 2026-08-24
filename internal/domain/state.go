package domain

import "fmt"

var taskTransitions = map[TaskStatus]map[TaskStatus]bool{
	TaskDraft:          {TaskReady: true, TaskPaused: true, TaskCancelled: true},
	TaskReady:          {TaskAssigned: true, TaskPaused: true, TaskCancelled: true},
	TaskAssigned:       {TaskRunning: true, TaskPaused: true, TaskCancelled: true},
	TaskRunning:        {TaskResultReceived: true, TaskRetryWaiting: true, TaskBlocked: true, TaskFailed: true, TaskPaused: true, TaskCancelled: true},
	TaskResultReceived: {TaskValidating: true, TaskRetryWaiting: true, TaskBlocked: true, TaskFailed: true},
	TaskValidating:     {TaskPassed: true, TaskRetryWaiting: true, TaskBlocked: true, TaskFailed: true},
	TaskPassed:         {TaskCompleted: true},
	TaskRetryWaiting:   {TaskAssigned: true, TaskBlocked: true, TaskFailed: true, TaskCancelled: true},
	TaskPaused:         {TaskReady: true, TaskAssigned: true, TaskRunning: true, TaskCancelled: true},
}

func ValidateTaskTransition(from, to TaskStatus) error {
	if from == to {
		return nil
	}
	if !taskTransitions[from][to] {
		return fmt.Errorf("invalid task transition %s -> %s", from, to)
	}
	return nil
}

var projectTransitions = map[ProjectStatus]map[ProjectStatus]bool{
	ProjectCreated:         {ProjectBaselinePending: true, ProjectPaused: true},
	ProjectBaselinePending: {ProjectReady: true, ProjectPaused: true, ProjectBlocked: true},
	ProjectReady:           {ProjectActive: true, ProjectPaused: true, ProjectBlocked: true},
	ProjectActive:          {ProjectValidating: true, ProjectPaused: true, ProjectBlocked: true},
	ProjectValidating:      {ProjectActive: true, ProjectDeliveryReady: true, ProjectBlocked: true},
	ProjectDeliveryReady:   {ProjectAwaitingUser: true, ProjectActive: true},
	ProjectAwaitingUser:    {ProjectAccepted: true, ProjectActive: true},
	ProjectAccepted:        {ProjectReleased: true},
	ProjectPaused:          {ProjectReady: true, ProjectActive: true, ProjectBlocked: true},
	ProjectBlocked:         {ProjectReady: true, ProjectActive: true, ProjectPaused: true},
}

func ValidateProjectTransition(from, to ProjectStatus) error {
	if from == to {
		return nil
	}
	if !projectTransitions[from][to] {
		return fmt.Errorf("invalid project transition %s -> %s", from, to)
	}
	return nil
}
