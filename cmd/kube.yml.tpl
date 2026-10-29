# Operator-owned Kubernetes pod for podman kube play. Kive does not
# enforce these fields. Placement reservations are not translated into
# resource limits. Relax securityContext, emptyDir mounts, or the
# pids-limit annotation when the image cannot use them.
# podman kube play has no podman run --init equivalent.
#
# Uncomment the data volumeMount and volume to bind the job data
# directory. Deploy renders {{ .JobPath }} to the worker job directory.

apiVersion: v1
kind: Pod
metadata:
  name: {{POD_NAME}}
  annotations:
    io.podman.annotations.pids-limit/app: "256"
spec:
  restartPolicy: Always
  containers:
    - name: app
      image: replace-me
      securityContext:
        runAsUser: 65534
        runAsGroup: 65534
        readOnlyRootFilesystem: true
        allowPrivilegeEscalation: false
        capabilities:
          drop:
            - ALL
      volumeMounts:
        - name: tmp
          mountPath: /tmp
        - name: run
          mountPath: /run
        # - name: data
        #   mountPath: /data
  volumes:
    - name: tmp
      emptyDir:
        medium: Memory
        sizeLimit: 64Mi
    - name: run
      emptyDir:
        medium: Memory
        sizeLimit: 16Mi
    # - name: data
    #   hostPath:
    #     path: {{ .JobPath }}/data
    #     type: DirectoryOrCreate
