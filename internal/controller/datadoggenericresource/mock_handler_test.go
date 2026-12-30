package datadoggenericresource

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/DataDog/datadog-operator/api/datadoghq/v1alpha1"
)

const mockSubresource v1alpha1.SupportedResourcesType = "mock_resource"

var (
	mockResourceID         = "mock-id"
	mockResourceCreator    = "mock-creator"
	errMockGet             error
	errMockUpdate          error
	errMockDelete          error
	errMockCreate          error
	mockCreateCalls        int
	mockGetCalls           int
	mockGetIDs             []string
	mockUpdateCalls        int
	mockDeleteCalls        int
	mockRefreshStateCalls  int
	errMockRefreshState    error
	mockRefreshStateResult *string
	// mockLastJSONSpec is the jsonSpec passed to the last create or update.
	mockLastJSONSpec string
)

// MockHandler is a test double for ResourceHandler.
type MockHandler struct{}

func (h *MockHandler) createResource(_ context.Context, instance *v1alpha1.DatadogGenericResource) (CreateResult, error) {
	mockCreateCalls++
	mockLastJSONSpec = instance.Spec.JsonSpec
	if errMockCreate != nil {
		return CreateResult{}, errMockCreate
	}
	now := metav1.Now()
	return CreateResult{
		ID:          mockResourceID,
		CreatedTime: &now,
		Creator:     mockResourceCreator,
	}, nil
}

func (h *MockHandler) getResource(_ context.Context, instance *v1alpha1.DatadogGenericResource) error {
	mockGetCalls++
	mockGetIDs = append(mockGetIDs, instance.Status.Id)
	return errMockGet
}

func (h *MockHandler) updateResource(_ context.Context, instance *v1alpha1.DatadogGenericResource) error {
	mockUpdateCalls++
	mockLastJSONSpec = instance.Spec.JsonSpec
	return errMockUpdate
}

func (h *MockHandler) deleteResource(context.Context, *v1alpha1.DatadogGenericResource) error {
	mockDeleteCalls++
	return errMockDelete
}

func (h *MockHandler) refreshState(context.Context, *v1alpha1.DatadogGenericResource) (remoteRead, error) {
	mockRefreshStateCalls++
	if errMockRefreshState != nil {
		return remoteRead{}, errMockRefreshState
	}
	return remoteRead{State: mockRefreshStateResult}, nil
}

func resetMockHandlerState() {
	mockResourceID = "mock-id"
	mockResourceCreator = "mock-creator"
	errMockGet = nil
	errMockUpdate = nil
	errMockDelete = nil
	errMockCreate = nil
	mockCreateCalls = 0
	mockGetCalls = 0
	mockGetIDs = nil
	mockUpdateCalls = 0
	mockDeleteCalls = 0
	mockRefreshStateCalls = 0
	errMockRefreshState = nil
	mockRefreshStateResult = nil
	mockLastJSONSpec = ""
}
