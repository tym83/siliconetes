# Conformance logs

`conformance-1/` is an internal test of the object store, not a conformance result of the machine.
The cluster was kind v1.38.0 with the real kube-apiserver, kube-controller-manager and kube-scheduler;
the emulated chip served only as their external etcd. The run (467 passed, 0 failed) shows that the
object store engine is indistinguishable from etcd for the API server.

Conformance of the machine counts only when the emulated machine itself serves the Kubernetes API,
runs the built-in controllers and the scheduler, and only kubelets are real. Those runs are recorded
in `logs/machine/`, with the real counts from the first run on.
