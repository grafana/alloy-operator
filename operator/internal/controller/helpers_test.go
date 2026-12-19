package controller

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

func condition(status, reason string) metav1.Condition {
	return metav1.Condition{Type: "Deployed", Status: metav1.ConditionStatus(status), Reason: reason}
}
