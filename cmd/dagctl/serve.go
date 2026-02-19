package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"dagctl/internal/dag"
	"github.com/spf13/cobra"
)

func newServeCmd(makeStore func() *dag.Store) *cobra.Command {
	var addr string
	var staticDir string

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve API endpoints and a static web viewer",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			info, err := os.Stat(staticDir)
			if err != nil {
				return fmt.Errorf("invalid --static-dir %q: %w", staticDir, err)
			}
			if !info.IsDir() {
				return fmt.Errorf("invalid --static-dir %q: not a directory", staticDir)
			}

			mux := http.NewServeMux()
			queryTimeout := 5 * time.Second

			mux.HandleFunc("/api/tasks", func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodGet:
					ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
					defer cancel()

					tasks, err := makeStore().ListTasks(ctx, "")
					if err != nil {
						log.Printf("serve /api/tasks failed: %v", err)
						http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
						return
					}

					if err := writeJSON(w, tasks); err != nil {
						log.Printf("serve /api/tasks write failed: %v", err)
					}
				case http.MethodPost:
					var req createTaskRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						http.Error(w, "invalid JSON body", http.StatusBadRequest)
						return
					}
					req.Title = strings.TrimSpace(req.Title)
					if req.Title == "" {
						http.Error(w, "title is required", http.StatusBadRequest)
						return
					}

					ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
					defer cancel()

					taskID, err := makeStore().AddTask(ctx, req.Title, req.Description)
					if err != nil {
						log.Printf("serve POST /api/tasks failed: %v", err)
						http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
						return
					}

					task, err := makeStore().GetTask(ctx, taskID)
					if err != nil {
						log.Printf("serve POST /api/tasks fetch failed: %v", err)
						http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
						return
					}

					w.WriteHeader(http.StatusCreated)
					if err := writeJSON(w, task); err != nil {
						log.Printf("serve POST /api/tasks write failed: %v", err)
					}
				default:
					w.Header().Set("Allow", http.MethodGet+", "+http.MethodPost)
					http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
				}
			})

			mux.HandleFunc("/api/tasks/", func(w http.ResponseWriter, r *http.Request) {
				if !requireGET(w, r) {
					return
				}

				taskID, ok := parseTaskLogsPath(r.URL.Path)
				if !ok {
					http.NotFound(w, r)
					return
				}
				if strings.TrimSpace(taskID) == "" {
					http.Error(w, "task id is required", http.StatusBadRequest)
					return
				}

				ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
				defer cancel()

				logs, err := makeStore().ListTaskLogs(ctx, taskID)
				if err != nil {
					switch {
					case errors.Is(err, dag.ErrTaskNotFound):
						http.Error(w, err.Error(), http.StatusNotFound)
					default:
						log.Printf("serve /api/tasks/{task}/logs failed: %v", err)
						http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
					}
					return
				}

				if err := writeJSON(w, logs); err != nil {
					log.Printf("serve /api/tasks/{task}/logs write failed: %v", err)
				}
			})

			mux.HandleFunc("/api/deps", func(w http.ResponseWriter, r *http.Request) {
				if !requireGET(w, r) {
					return
				}

				ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
				defer cancel()

				deps, err := makeStore().ListDependencies(ctx, "")
				if err != nil {
					log.Printf("serve /api/deps failed: %v", err)
					http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
					return
				}

				if err := writeJSON(w, deps); err != nil {
					log.Printf("serve /api/deps write failed: %v", err)
				}
			})

			mux.HandleFunc("/api/ready", func(w http.ResponseWriter, r *http.Request) {
				if !requireGET(w, r) {
					return
				}

				ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
				defer cancel()

				ready, err := makeStore().ListReadyTasks(ctx)
				if err != nil {
					log.Printf("serve /api/ready failed: %v", err)
					http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
					return
				}

				if err := writeJSON(w, ready); err != nil {
					log.Printf("serve /api/ready write failed: %v", err)
				}
			})

			mux.HandleFunc("/api/agents", func(w http.ResponseWriter, r *http.Request) {
				if !requireGET(w, r) {
					return
				}

				ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
				defer cancel()

				agents, err := makeStore().ListAgents(ctx)
				if err != nil {
					log.Printf("serve /api/agents failed: %v", err)
					http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
					return
				}

				if err := writeJSON(w, agents); err != nil {
					log.Printf("serve /api/agents write failed: %v", err)
				}
			})

			mux.HandleFunc("/api/tasks/resolve", func(w http.ResponseWriter, r *http.Request) {
				if !requireMethod(w, r, http.MethodPost) {
					return
				}

				var req resolveTaskRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					http.Error(w, "invalid JSON body", http.StatusBadRequest)
					return
				}

				ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
				defer cancel()

				task, err := makeStore().ResolveTaskConflict(ctx, req.TaskID, req.Status, req.ClaimedBy, req.Reason)
				if err != nil {
					switch {
					case errors.Is(err, dag.ErrTaskNotFound):
						http.Error(w, err.Error(), http.StatusNotFound)
					case errors.Is(err, dag.ErrBadStatus):
						http.Error(w, err.Error(), http.StatusBadRequest)
					case errors.Is(err, dag.ErrResolveTaskID), errors.Is(err, dag.ErrResolveReason), errors.Is(err, dag.ErrResolveClaim):
						http.Error(w, err.Error(), http.StatusBadRequest)
					case errors.Is(err, dag.ErrTaskConflict):
						http.Error(w, err.Error(), http.StatusConflict)
					default:
						log.Printf("serve /api/tasks/resolve failed: %v", err)
						http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
					}
					return
				}

				if err := writeJSON(w, task); err != nil {
					log.Printf("serve /api/tasks/resolve write failed: %v", err)
				}
			})

			mux.HandleFunc("/api/vetoes", func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodGet:
					ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
					defer cancel()

					vetoes, err := makeStore().ListActiveVetoes(ctx)
					if err != nil {
						log.Printf("serve /api/vetoes failed: %v", err)
						http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
						return
					}
					if err := writeJSON(w, vetoes); err != nil {
						log.Printf("serve /api/vetoes write failed: %v", err)
					}
				case http.MethodPost:
					var req vetoTaskRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						http.Error(w, "invalid JSON body", http.StatusBadRequest)
						return
					}

					ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
					defer cancel()
					if err := makeStore().AddTaskVeto(ctx, req.TaskID, req.Actor, req.Reason); err != nil {
						switch {
						case errors.Is(err, dag.ErrTaskNotFound):
							http.Error(w, err.Error(), http.StatusNotFound)
						default:
							log.Printf("serve POST /api/vetoes failed: %v", err)
							http.Error(w, err.Error(), http.StatusBadRequest)
						}
						return
					}
					w.WriteHeader(http.StatusCreated)
				default:
					w.Header().Set("Allow", http.MethodGet+", "+http.MethodPost)
					http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
				}
			})

			mux.HandleFunc("/api/vetoes/", func(w http.ResponseWriter, r *http.Request) {
				if !requireMethod(w, r, http.MethodDelete) {
					return
				}

				taskID, ok := parseVetoPath(r.URL.Path)
				if !ok {
					http.NotFound(w, r)
					return
				}
				actor := strings.TrimSpace(r.URL.Query().Get("actor"))
				if actor == "" {
					http.Error(w, "actor query parameter is required", http.StatusBadRequest)
					return
				}

				ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
				defer cancel()
				if err := makeStore().RemoveTaskVeto(ctx, taskID, actor); err != nil {
					log.Printf("serve DELETE /api/vetoes failed: %v", err)
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})

			mux.Handle("/", newSPAHandler(staticDir))

			server := &http.Server{
				Addr:              addr,
				Handler:           mux,
				ReadHeaderTimeout: 5 * time.Second,
				ReadTimeout:       15 * time.Second,
				WriteTimeout:      15 * time.Second,
				IdleTimeout:       60 * time.Second,
			}

			log.Printf("dagctl serve listening on %s (static dir: %s)", addr, staticDir)
			err = server.ListenAndServe()
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		},
	}

	cmd.Flags().StringVar(&addr, "addr", ":8080", "HTTP listen address")
	cmd.Flags().StringVar(&staticDir, "static-dir", "./web", "Directory to serve static files from")

	return cmd
}

func requireGET(w http.ResponseWriter, r *http.Request) bool {
	return requireMethod(w, r, http.MethodGet)
}

func requireMethod(w http.ResponseWriter, r *http.Request, expected string) bool {
	if r.Method == expected {
		return true
	}
	w.Header().Set("Allow", expected)
	http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	return false
}

type resolveTaskRequest struct {
	TaskID    string `json:"task_id"`
	Status    string `json:"status"`
	ClaimedBy string `json:"claimed_by"`
	Reason    string `json:"reason"`
}

type createTaskRequest struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

type vetoTaskRequest struct {
	TaskID string `json:"task_id"`
	Actor  string `json:"actor"`
	Reason string `json:"reason"`
}

func writeJSON(w http.ResponseWriter, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	return json.NewEncoder(w).Encode(v)
}

func newSPAHandler(staticDir string) http.Handler {
	staticFS := os.DirFS(staticDir)
	fileServer := http.FileServer(http.Dir(staticDir))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}

		if staticPathExists(staticFS, r.URL.Path) {
			fileServer.ServeHTTP(w, r)
			return
		}
		if !staticPathExists(staticFS, "/index.html") {
			http.NotFound(w, r)
			return
		}

		indexReq := r.Clone(r.Context())
		indexURL := *r.URL
		indexURL.Path = "/index.html"
		indexURL.RawPath = ""
		indexReq.URL = &indexURL
		fileServer.ServeHTTP(w, indexReq)
	})
}

func staticPathExists(staticFS fs.FS, requestPath string) bool {
	cleanPath := path.Clean("/" + requestPath)
	name := strings.TrimPrefix(cleanPath, "/")
	if name == "" {
		name = "."
	}

	info, err := fs.Stat(staticFS, name)
	if err != nil {
		return false
	}
	if !info.IsDir() {
		return true
	}

	_, err = fs.Stat(staticFS, path.Join(name, "index.html"))
	return err == nil
}

func parseTaskLogsPath(requestPath string) (string, bool) {
	trimmed := strings.TrimPrefix(requestPath, "/api/tasks/")
	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) != 2 {
		return "", false
	}
	if parts[0] == "" || parts[1] != "logs" {
		return "", false
	}
	return parts[0], true
}

func parseVetoPath(requestPath string) (string, bool) {
	trimmed := strings.TrimPrefix(requestPath, "/api/vetoes/")
	taskID := strings.Trim(trimmed, "/")
	if taskID == "" || strings.Contains(taskID, "/") {
		return "", false
	}
	return taskID, true
}
