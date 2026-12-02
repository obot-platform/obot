package v1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// VMCPUpdate records that a vMCP's definition changed, so its open connections can be told
// to list their tools again.
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VMCPUpdate struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata"`

	Spec   VMCPUpdateSpec `json:"spec"`
	Status EmptyStatus    `json:"status"`
}

type VMCPUpdateSpec struct {
	VMCPID string `json:"vmcpID,omitempty"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

type VMCPUpdateList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`
	Items           []VMCPUpdate `json:"items"`
}
