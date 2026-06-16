(ns frontend.fs.remote-fs
  "Remote FS backend: all file I/O proxied via HTTP to the co-hosted Go server.
   Paths use the remote:// scheme. Requests are same-origin (nginx routes /_fs/*)."
  (:require [clojure.string :as string]
            [frontend.db :as db]
            [frontend.fs.protocol :as protocol]
            [logseq.common.path :as path]
            [promesa.core :as p]))

(defn- rpath
  "Strip remote://graphname prefix -> bare relative path for the Go server.
   e.g. remote://graph/pages/foo.md -> pages/foo.md
   Strips all leading slashes to guard against double-slash inputs."
  [url]
  (when url
    (-> url
        (string/replace-first #"^remote://[^/]*" "")
        (string/replace #"^/+" ""))))

(defn- check-ok
  "Reject a fetch Response whose status is not 2xx by returning a rejected promise."
  [response]
  (if (.-ok response)
    response
    (p/rejected (js/Error. (str "HTTP error " (.-status response) ": " (.-statusText response))))))

(defn- <json [url]
  (-> (js/fetch url)
      (p/then check-ok)
      (p/then #(.json %))
      (p/then #(js->clj % :keywordize-keys true))))

(defn- <text [url]
  (-> (js/fetch url)
      (p/then check-ok)
      (p/then #(.text %))))

(defn- <post [url body]
  (js/fetch url (clj->js {:method  "POST"
                           :headers {"Content-Type" "application/json"}
                           :body    (.stringify js/JSON (clj->js body))})))

(defrecord RemoteFs []
  protocol/Fs

  (mkdir! [_this dir]
    (js/fetch (str "/_fs/mkdir?path=" (js/encodeURIComponent (rpath dir)))
              (clj->js {:method "POST"})))

  (mkdir-recur! [_this dir]
    (js/fetch (str "/_fs/mkdir?path=" (js/encodeURIComponent (rpath dir)) "&recur=true")
              (clj->js {:method "POST"})))

  (readdir [_this dir]
    (-> (<json (str "/_fs/readdir?path=" (js/encodeURIComponent (rpath dir))))
        (p/then (fn [result]
                  (mapv #(path/path-join dir %) (:paths result))))))

  (unlink! [_this _repo fpath _opts]
    (js/fetch (str "/_fs/unlink?path=" (js/encodeURIComponent (rpath fpath)))
              (clj->js {:method "DELETE"})))

  (rmdir! [_this _dir]
    nil)

  (read-file [_this dir rel-path _opts]
    (let [abs (path/path-join dir rel-path)]
      (<text (str "/_fs/read?path=" (js/encodeURIComponent (rpath abs))))))

  (write-file! [_this repo dir rel-path content _opts]
    (let [server-path (rpath (path/path-join dir rel-path))]
      (-> (<post "/_fs/write" {:path server-path :content content})
          (p/then check-ok)
          (p/then (fn [_]
                    (db/set-file-content! repo rel-path content)
                    (db/set-file-last-modified-at! repo rel-path (js/Date.)))))))

  (rename! [_this _repo old-path new-path]
    (<post "/_fs/rename" {:old-path (rpath old-path) :new-path (rpath new-path)}))

  (copy! [_this _repo old-path new-path]
    (<post "/_fs/copy" {:old-path (rpath old-path) :new-path (rpath new-path)}))

  (stat [_this fpath]
    (<json (str "/_fs/stat?path=" (js/encodeURIComponent (rpath fpath)))))

  (open-dir [_this dir]
    (-> (<json (str "/_fs/open-dir?path=" (js/encodeURIComponent (rpath dir))))
        (p/then (fn [result]
                  {:path  dir
                   :files (mapv (fn [f]
                                  {:path    (path/path-join dir (:path f))
                                   :content (:content f)
                                   :size    (:size f)
                                   :mtime   (:mtime f)})
                                (:files result))}))))

  (get-files [_this dir]
    (-> (<json (str "/_fs/get-files?path=" (js/encodeURIComponent (rpath dir))))
        (p/then (fn [result]
                  (mapv (fn [f]
                          {:path    (path/path-join dir (:path f))
                           :content (:content f)
                           :size    (:size f)
                           :mtime   (:mtime f)})
                        result)))))

  (watch-dir! [_this _dir _options]
    nil)

  (unwatch-dir! [_this _dir]
    nil))
